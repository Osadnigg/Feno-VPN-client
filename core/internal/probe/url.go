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

	// askAgainAfter is the pause before a balancer that has just woken and does not answer is asked again.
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
	// Wake returns after the observatory has looked around, and tells whether it is worth asking the exit again.
	Wake(ctx context.Context, tag string) bool
}

// BatchURLTest measures how long each exit takes to answer a request for url. It asks several times and takes the best one: the first request
// also pays for the handshakes with the server. observers is nil when nobody sleeps.
func BatchURLTest(ctx context.Context, box Box, tags []string, url string, concurrency int, timeout time.Duration, observers Observers) []*URLTestResult {
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	test := urlTest{url, timeout, observers}
	results := batch[URLTestResult]{
		run: test.run,
		fail: func(tag string, err error) *URLTestResult {
			now := time.Now()
			return &URLTestResult{Tag: tag, Error: err, Started: now, Finished: now}
		},
		publish: URLReporter.put,
	}.start(ctx, box, tags, concurrencyOf(concurrency))
	URLReporter.drop(results)
	return results
}

// fewSilent is how many silent exits are asked again at most.
const fewSilent = 20

// AskSilentAgain gives a few silent exits among others that answered a second try, now that the others are done: all at once, with balancers
// that ask dozens of servers each, can be too much for the line or for the provider. When nobody answered, it is the network, and when many did
// not, the user would only wait longer.
func AskSilentAgain(ctx context.Context, box Box, results []*URLTestResult, url string, timeout time.Duration) {
	var tags []string
	var places []int
	for i, result := range results {
		if result.Error != nil && !errors.Is(result.Error, ErrTestAborted) {
			tags, places = append(tags, result.Tag), append(places, i)
		}
	}
	if len(tags) == 0 || len(tags) == len(results) || len(tags) > fewSilent || ctx.Err() != nil {
		return
	}
	for n, again := range BatchURLTest(ctx, box, tags, url, len(tags), timeout, nil) {
		if again.Error == nil {
			results[places[n]] = again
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

// ask divides the time of an exit behind a sleeping observatory: a good blind choice answers within the first third. After that the observatory
// is woken, and the rest is for the server that it has found, because a connection leads there too. So a silent balancer takes hardly longer than
// any other silent server.
func (t urlTest) ask(ctx context.Context, exit *exit) (time.Duration, error) {
	if t.observers == nil || !t.observers.Blind(exit.tag) {
		return t.measure(ctx, exit, t.timeout)
	}
	blindly := t.timeout / 3
	took, err := t.measure(ctx, exit, blindly)
	if ctx.Err() != nil || !t.observers.Wake(ctx, exit.tag) {
		return took, err
	}
	if found, foundErr := t.measureAwake(ctx, exit, t.timeout-blindly); foundErr == nil || err != nil {
		return found, foundErr
	}
	return took, nil
}

// measureAwake asks again while there is time, and takes the first answer. Over a slow line an observatory with dozens of servers knows none of
// them yet when it counts as awake. Until then its balancer has only the fallback, which may refuse at once or keep a request waiting for ever,
// and only a new connection gets the server that has been found in the meantime.
func (t urlTest) measureAwake(ctx context.Context, exit *exit, timeout time.Duration) (time.Duration, error) {
	type answer struct {
		took time.Duration
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	end := time.Now().Add(timeout)
	answers, asked := make(chan answer), 0
	ask := func() {
		asked++
		go func() {
			took, err := t.measure(ctx, exit, time.Until(end))
			answers <- answer{took, err}
		}()
	}
	defer func() { // nobody may use the exit after this
		cancel()
		for ; asked > 0; asked-- {
			<-answers
		}
	}()
	again := time.NewTicker(askAgainAfter)
	defer again.Stop()
	var problem error
	for ask(); ; {
		select {
		case got := <-answers:
			asked--
			if got.err == nil {
				return got.took, nil
			}
			if problem == nil {
				problem = got.err
			}
			if asked == 0 && (ctx.Err() != nil || time.Until(end) < askAgainAfter) {
				return 0, problem
			}
		case <-again.C:
			if ctx.Err() == nil && time.Until(end) > shortWait {
				ask()
			} else if asked == 0 {
				return 0, problem
			}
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
