// FenOsa · 2026-12-23 · GPL-3.0

package probe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

const (
	// drainLimit is how much of an answer is read. The connection can serve a second request only after the whole answer has been read.
	drainLimit = 64 << 10

	// shortWait is what reading the answer and each further request may take in any case. Nobody notices it.
	shortWait = 100 * time.Millisecond

	// warmLimit is what a further request may take at most: nobody is helped by a more exact number for a server that slow.
	warmLimit = 2 * time.Second

	// warmRequests is how many further requests there are while warmTime lasts. A single one says little: from one check to the next it can take
	// half as long again, though nothing has changed.
	warmRequests = 3
	warmTime     = 500 * time.Millisecond

	// askAgainAfter is the pause before a balancer that has just woken and does not answer is asked again. Each further pause is twice as long:
	// on a slow line the answer may be on its way.
	askAgainAfter = 700 * time.Millisecond
)

// URLReporter holds the results of BatchURLTest that the window has not fetched.
var URLReporter inbox[URLTestResult]

// URLTestResult says how long an exit took to answer.
type URLTestResult struct {
	Duration time.Duration
	Tag      string
	Error    error
	Started  time.Time
	Finished time.Time
}

// Observers know the exits behind a balancer whose observatory sleeps. Such a balancer chooses blindly: it takes its fallback, which may be far
// slower than the server that a connection gets, or dead.
type Observers interface {
	Blind(tag string) bool
	// Wake starts the observatory and tells from when on the balancer knows its servers. If it is not ok, the balancer still chooses blindly.
	Wake(ctx context.Context, tag string) (known time.Time, ok bool)
	// Wakes is how many of them may be measured at once.
	Wakes() *Pace
	// Heard tells how long the first answer of an exit took, with the handshakes before it.
	Heard(took time.Duration)
}

// BatchURLTest measures how long each exit takes to answer a request for url. It asks several times and takes the best one: the first request
// also pays for the handshakes with the server. observers is nil when nobody sleeps. The balancers with a sleeping observatory come last: what it
// asks around fills the line, and every other exit would seem slower than it is.
func BatchURLTest(ctx context.Context, box Box, tags []string, url string, concurrency int, timeout time.Duration, observers Observers) []*URLTestResult {
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	test := urlTest{url, timeout, observers}
	all := batch[URLTestResult]{
		run: test.run,
		fail: func(tag string, err error) *URLTestResult {
			now := time.Now()
			return &URLTestResult{Tag: tag, Error: err, Started: now, Finished: now}
		},
		publish: URLReporter.put,
	}
	results := make([]*URLTestResult, len(tags))
	for _, isBlind := range []bool{false, true} {
		var some []string
		var places []int
		for i, tag := range tags {
			if (observers != nil && observers.Blind(tag)) == isBlind {
				some, places = append(some, tag), append(places, i)
			}
		}
		for n, result := range all.start(ctx, box, some, concurrencyOf(concurrency)) {
			results[places[n]] = result
		}
	}
	URLReporter.drop(results)
	return results
}

// FewSilent is how many silent exits are asked again at first.
const FewSilent = 12

// AskSilentAgain gives the silent exits among others that answered a second try, now that the others are done: all at once, with balancers
// that ask dozens of servers each, can be too much for the line or for the provider. When nobody answered, it is the network, unless there is
// only one. A few go first: when none of them answers either, the exits are dead, and the user would only wait longer for the rest.
func AskSilentAgain(ctx context.Context, box Box, results []*URLTestResult, url string, timeout time.Duration) {
	var silent []int
	for i, result := range results {
		if result.Error != nil && !errors.Is(result.Error, ErrTestAborted) {
			silent = append(silent, i)
		}
	}
	if len(silent) == len(results) && len(silent) > 1 {
		return
	}
	first, rest := FewFirst(silent, FewSilent)
	for _, places := range [][]int{first, rest} {
		if len(places) == 0 || ctx.Err() != nil {
			return
		}
		tags := make([]string, len(places))
		for n, place := range places {
			tags[n] = results[place].Tag
		}
		answered := false
		for n, again := range BatchURLTest(ctx, box, tags, url, FewSilent, timeout, nil) {
			if again.Error == nil {
				results[places[n]], answered = again, true
			}
		}
		if !answered {
			return
		}
	}
}

type urlTest struct {
	url       string
	timeout   time.Duration
	observers Observers
}

func (t urlTest) run(ctx context.Context, exit *exit) *URLTestResult {
	result := &URLTestResult{Tag: exit.tag, Started: time.Now()}
	result.Duration, result.Error = t.ask(ctx, exit)
	result.Finished = time.Now()
	return result
}

// ask wakes the observatory of a balancer first, and gives it the time that it needs on top.
func (t urlTest) ask(ctx context.Context, exit *exit) (time.Duration, error) {
	if t.observers != nil && t.observers.Blind(exit.tag) {
		if !t.observers.Wakes().Take(ctx) {
			return 0, ctx.Err()
		}
		defer t.observers.Wakes().Free()
		if known, awake := t.observers.Wake(ctx, exit.tag); awake {
			return t.measureAwake(ctx, exit, known)
		}
	}
	return t.measure(ctx, exit, t.timeout)
}

// measureAwake measures a balancer that knows its servers only from a moment on. Until then it has its fallback, and the very first request goes
// there. When that one is answered, the balancer is asked once more after the moment, because a connection leads to what it has found by then,
// and because the observatory has filled the line meanwhile.
// Otherwise it is asked again and again, and the first answer counts: only a new connection gets a server that has been found in the meantime,
// and a dead fallback may refuse at once or keep a request waiting for ever.
func (t urlTest) measureAwake(ctx context.Context, exit *exit, known time.Time) (time.Duration, error) {
	type answer struct {
		blind bool
		took  time.Duration
		err   error
	}
	ctx, cancel := context.WithCancel(ctx)
	end := known.Add(t.timeout * 2 / 3)
	answers, waiting := make(chan answer), 0
	ask := func(blind bool) {
		waiting++
		go func() {
			took, err := t.measure(ctx, exit, time.Until(end))
			answers <- answer{blind, took, err}
		}()
	}
	defer func() { // nobody may use the exit after this
		cancel()
		for ; waiting > 0; waiting-- {
			<-answers
		}
	}()
	pause := askAgainAfter
	again := time.NewTimer(pause)
	defer again.Stop()
	moment := time.NewTimer(time.Until(known))
	defer moment.Stop()

	var fallback time.Duration // what the first request took, if it was answered
	var problem error
	giveUp := func() (time.Duration, error) {
		if fallback > 0 {
			return fallback, nil
		}
		return 0, problem
	}
	for ask(true); ; {
		select {
		case got := <-answers:
			waiting--
			switch {
			case got.err != nil:
				if problem == nil {
					problem = got.err
				}
			case got.blind:
				fallback = max(got.took, 1)
			default:
				return got.took, nil
			}
		case <-moment.C:
			ask(false)
			pause = askAgainAfter
			again.Reset(pause)
		case <-again.C:
			pause *= 2
			again.Reset(pause)
			if (fallback == 0 || !time.Now().Before(known)) && time.Until(end) > shortWait {
				ask(false)
			}
		}
		if waiting == 0 && (ctx.Err() != nil || time.Until(end) <= shortWait) {
			return giveUp()
		}
	}
}

func (t urlTest) measure(ctx context.Context, exit *exit, timeout time.Duration) (time.Duration, error) {
	if err := exit.awaitTunnels(ctx); err != nil {
		return 0, err
	}
	dialer, disconnect := exit.connect(ctx)
	defer disconnect()
	client := dialer.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	first, later := exit.timeouts(true, timeout)
	took, err := timeRequest(ctx, client, t.url, first, true)
	if err != nil {
		return 0, err
	}
	if t.observers != nil {
		t.observers.Heard(took)
	}
	begin := time.Now()
	for left := warmRequests - 1; left >= 0 && time.Since(begin) < warmTime; left-- {
		// Only a quicker answer counts, so it makes no sense to wait longer for it than for the quickest one so far.
		again, err := timeRequest(ctx, client, t.url, min(later, max(took, shortWait), warmLimit), left > 0)
		if err != nil {
			break
		}
		took = min(took, again)
	}
	return took, nil
}

// timeRequest returns the time until the answer begins. With reuse it reads the answer too, so that the next request finds the connection open.
func timeRequest(ctx context.Context, client *http.Client, url string, timeout time.Duration, reuse bool) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	begin := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	took := time.Since(begin)
	if reuse {
		defer time.AfterFunc(max(took, shortWait), cancel).Stop() // an answer without an end must not hold up the result
		_, _ = io.CopyN(io.Discard, response.Body, drainLimit)
	}
	return took, nil
}
