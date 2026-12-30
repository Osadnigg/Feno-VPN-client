// FenOsa · 2026-12-24 · GPL-3.0

package mobile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"FenOsaCore/internal/firstway"

	"github.com/sagernet/sing-box/common/certificate"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/metadata"
)

// answer is what a subscription address said, with everything that the provider put into the headers.
type answer struct {
	*document
	Title    string `json:"title,omitempty"`
	Up       int64  `json:"up"`
	Down     int64  `json:"down"`
	Total    int64  `json:"total"`
	Expires  int64  `json:"expires"`  // seconds since 1970
	Interval int    `json:"interval"` // hours
	Site     string `json:"site,omitempty"`
	Support  string `json:"support,omitempty"`
	Announce string `json:"announce,omitempty"`
	Error    string `json:"error,omitempty"`
	HasNotes bool   `json:"hasNotes,omitempty"` // the provider has said something of the above
	IsAlone  bool   `json:"isAlone,omitempty"`  // it has not told how it describes the servers to other apps, though it may on another day
}

const maxAnswer = 32 << 20

type dialFunc = func(ctx context.Context, network, address string) (net.Conn, error)

// throughServer leads through the running connection. Without one there is nothing.
func (e *Engine) throughServer() dialFunc {
	// Wait for a switch to settle. A busy engine must not look disconnected.
	e.mu.Lock()
	now := e.running
	e.mu.Unlock()
	if now == nil {
		return nil
	}
	server, found := now.Outbound().Outbound(proxyTag)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if !found {
			return nil, net.ErrClosed
		}
		return server.DialContext(ctx, network, metadata.ParseSocksaddr(address))
	}
}

// anyWay asks directly and, when the network does not let it, once more through the running connection.
func anyWay[T any](e *Engine, ask func(dialFunc) (T, error)) (T, error) {
	answer, err := ask(nil)
	var network *url.Error
	if err == nil || !errors.As(err, &network) {
		return answer, err
	}
	dial := e.throughServer()
	if dial == nil {
		return answer, err
	}
	if other, second := ask(dial); second == nil || !errors.As(second, &network) {
		return other, second
	}
	return answer, err
}

// client does not depend on the certificates of the phone alone: those of old ones have expired.
func client(timeout time.Duration, mozilla bool, dial dialFunc) *http.Client {
	if dial == nil {
		dial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if mozilla {
		store, err := certificate.NewStore(context.Background(), log.NewNOPFactory().Logger(), option.CertificateOptions{Store: "mozilla"})
		if err == nil {
			config.RootCAs = store.Pool()
		}
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: dial, TLSClientConfig: config, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second,
		DisableKeepAlives: true,
	}}
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// FetchSubscription asks the provider. headers is a JSON object; what is in it goes only to the host of the address. saved is a JSON list
// of servers, the likeliest first: without a connection one of them helps when the provider cannot be reached directly.
func (e *Engine) FetchSubscription(address string, headers string, saved string, mozilla bool) string {
	// Keep every request, including requests under another app name, on
	// the selected VPN. Only a disconnected engine should use a direct dial.
	dial := e.throughServer()
	result, err := fetchComplete(address, headers, mozilla, dial)
	blockedEverywhere := false
	if dial == nil && isBlocked(err) {
		other, second, asked := e.fetchThroughSaved(address, headers, saved, mozilla)
		if blockedEverywhere = asked && isBlocked(second); asked && !blockedEverywhere {
			result, err = other, second
		}
	}
	if err != nil {
		// The address is a secret, and errors of Go repeat it.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		if result == nil {
			result = &answer{}
		}
		result.document, result.Error = &document{}, friendly(err)
		if blockedEverywhere {
			result.Error += " Через сохранённые серверы тоже не вышло."
		}
	}
	// With the traffic or the devices used up some send nothing else and say why in the announcement.
	if result.Error != "" && result.Announce != "" {
		result.Error += "\nОбъявление провайдера: " + result.Announce
	}
	return string(mustJSON(result))
}

// isBlocked: the network, and not the provider, seems to have answered: with nothing, with a part, or with a page that forbids.
func isBlocked(err error) bool {
	var network *url.Error
	var status badStatus
	return errors.As(err, &network) || errors.Is(err, errWebPage) || errors.As(err, &status) && (status == 403 || status == 451)
}

const (
	enoughSaved   = 12
	savedPatience = 20 * time.Second
)

// fetchThroughSaved asks through the first of the saved servers that reaches the provider. They run in a box of their own, without the
// tunnel and without an entrance for other apps, and it is gone when this returns. asked: there were servers to try.
func (e *Engine) fetchThroughSaved(address, headers, saved string, mozilla bool) (result *answer, err error, asked bool) {
	var servers []*Server
	if json.Unmarshal([]byte(saved), &servers) != nil || len(servers) == 0 {
		return nil, nil, false
	}
	bench := newBench(e.platform, servers[:min(len(servers), enoughSaved)], mozilla)
	defer bench.close()
	var usable []int
	for i, isUsable := range bench.usable {
		if isUsable {
			usable = append(usable, i)
		}
	}
	if len(usable) == 0 {
		return nil, nil, false
	}
	through := func(ctx context.Context, n int) dialFunc {
		tag := strconv.Itoa(usable[n])
		server, found := bench.box.Outbound().Outbound(tag)
		return func(dialing context.Context, network, address string) (net.Conn, error) {
			if !found {
				return nil, net.ErrClosed
			}
			dialing, cancel := context.WithCancel(dialing)
			defer cancel()
			defer context.AfterFunc(ctx, cancel)()
			conn, err := server.DialContext(dialing, network, metadata.ParseSocksaddr(address))
			if err == nil {
				context.AfterFunc(ctx, func() { _ = conn.Close() })
			}
			return conn, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	_, first := firstway.Take(ctx, len(usable), firstway.Pause, func(ctx context.Context, n int) (bool, bool) {
		if tag := strconv.Itoa(usable[n]); bench.Blind(tag) {
			// Until its observatory has looked around, only the fallback answers.
			if known, ok := bench.Wake(ctx, tag); ok {
				select {
				case <-time.After(time.Until(known)):
				case <-ctx.Done():
				}
			}
		}
		_, err := fetchSubscription(address, headers, mozilla, through(ctx, n), savedPatience)
		return true, !isBlocked(err)
	})
	if first < 0 {
		return nil, &url.Error{Op: "Get", Err: errors.New("no server helped")}, true
	}
	all, done := context.WithTimeout(context.Background(), 2*time.Minute)
	defer done()
	result, err = fetchComplete(address, headers, mozilla, through(all, first))
	if err == nil {
		e.note("the subscription came through a saved server, without a connection")
	}
	return result, err, true
}

func friendly(err error) string {
	var dns *net.DNSError
	var timeout net.Error
	switch {
	case errors.As(err, &dns):
		return "Не удалось найти сервер провайдера. Проверьте ссылку и интернет."
	case errors.As(err, &timeout) && timeout.Timeout():
		return "Провайдер не ответил вовремя. Попробуйте ещё раз."
	}
	return err.Error()
}

var (
	errDeviceLimit = errors.New("Провайдер не пускает: достигнут предел устройств на этой подписке.")
	errNeedsDevice = errors.New("Провайдер требует ID устройства. Включите «Передавать ID устройства» для этой подписки.")
	errOtherDevice = errors.New("Провайдер не принял ID этого устройства. Напишите в его поддержку.")
	errBlocked     = errors.New("Провайдер заблокировал это устройство. Напишите в его поддержку.")
	errWebPage     = errors.New("По этой ссылке открывается страница сайта, а не подписка. Скопируйте ссылку на саму подписку.")
)

// isRefusal: the provider has said why, so it is not about the name of the app.
func isRefusal(err error) bool {
	return errors.Is(err, errDeviceLimit) || errors.Is(err, errNeedsDevice) || errors.Is(err, errOtherDevice) || errors.Is(err, errBlocked)
}

// badStatus is an answer that is no subscription and does not say why.
type badStatus int

func (s badStatus) Error() string {
	return fmt.Sprintf("Провайдер ответил ошибкой %d.", int(s))
}

func (s badStatus) mayBeAboutTheApp() bool {
	return s == 403 || s == 404 || s == 406 || s == 451 || s >= 500
}

const (
	nameOfIncy = "INCY/2.1.0"
	nameOfHapp = "Happ/2.0"

	patience      = 40 * time.Second
	shortPatience = 15 * time.Second // for what is good to know, but not needed
)

var knownNames = []string{nameOfIncy, nameOfHapp}

// fetchComplete asks more than once when the first answer has links: they may leave out what the same server is to other apps. Without another
// answer the first one is good enough.
func fetchComplete(address, headers string, mozilla bool, dial dialFunc) (*answer, error) {
	result, name, err := fetchByKnownName(address, headers, mozilla, dial)
	// An answer for Happ comes when INCY has been turned away already.
	if err != nil || name == nameOfHapp || !slices.ContainsFunc(result.Servers, isFromLink) {
		return result, err
	}
	others, from, hasFailed := fetchForOthers(address, headers, name, mozilla, dial)
	completeByTwins(result.Servers, others)
	completeByName(result.Servers, others, from)
	result.IsAlone = hasFailed
	return result, nil
}

// fetchForOthers asks as the apps that providers give more to than links: whole configurations. known is the name that the first answer is for.
// Has no app got a configuration, and one of them no answer, then it hasFailed.
func fetchForOthers(address, headers, known string, mozilla bool, dial dialFunc) (servers []*Server, from string, hasFailed bool) {
	for _, name := range []string{nameOfHapp, nameOfIncy} {
		if name == known {
			continue
		}
		other, err := fetchSubscription(address, renamed(headers, name), mozilla, dial, shortPatience)
		if isRefusal(err) {
			return servers, from, true
		}
		if err != nil || len(other.Servers) == 0 {
			hasFailed = true
			continue
		}
		if hasConfigs := slices.ContainsFunc(other.Servers, func(server *Server) bool { return server.JSON }); hasConfigs || servers == nil {
			servers, from = other.Servers, name
			if hasConfigs {
				return servers, from, false
			}
		}
	}
	return servers, from, hasFailed
}

// renamed are the same headers under the name of another app.
func renamed(headers, name string) string {
	extra := map[string]string{}
	_ = json.Unmarshal([]byte(headers), &extra)
	extra["User-Agent"] = name
	return string(mustJSON(extra))
}

// fetchByKnownName asks under the name of Feno. Some providers serve only the apps they know by name, and the others get an error that looks like
// a breakdown. Such a provider is asked again under names that providers know. The name that the answer is for comes with it, empty for that of Feno.
func fetchByKnownName(address, headers string, mozilla bool, dial dialFunc) (*answer, string, error) {
	result, err := fetchSubscription(address, headers, mozilla, dial, patience)
	var status badStatus
	// Some providers answer an unknown app with HTTP 200 and a subscription made
	// only of placeholder links. Treat that the same way as an app-specific HTTP
	// error and retry with the formats used by known clients.
	appSpecific := errors.As(err, &status) && status.mayBeAboutTheApp()
	if err == nil && result != nil && len(result.Servers) == 0 && result.Problem != "" {
		appSpecific = true
	}
	if !appSpecific {
		return result, "", err
	}
	for _, name := range knownNames {
		other, problem := fetchSubscription(address, renamed(headers, name), mozilla, dial, patience)
		// A refusal with a reason tells the user more than the silent one.
		if (problem == nil && other != nil && len(other.Servers) > 0) || isRefusal(problem) {
			return other, name, problem
		}
	}
	extra := map[string]string{}
	_ = json.Unmarshal([]byte(headers), &extra)
	if status >= 500 && extra["x-hwid"] == "" {
		return result, "", fmt.Errorf("%w Возможно, ему нужен ID устройства: включите его и повторите.", err)
	}
	return result, "", err
}

// fetchSubscription: with an error too there may be an answer, with what the provider has said about the subscription.
func fetchSubscription(address, headers string, mozilla bool, dial dialFunc, patience time.Duration) (*answer, error) {
	at, err := url.Parse(strings.TrimSpace(address))
	if err != nil || at.Host == "" || at.Scheme != "https" && at.Scheme != "http" {
		return nil, errors.New("Это не похоже на ссылку. Она должна начинаться с https://")
	}
	if at.Scheme == "http" && !isLoopback(at.Hostname()) {
		return nil, errors.New("Ссылка http:// не защищена: по дороге её может прочитать и подменить кто угодно. Попросите у провайдера https://")
	}
	request, err := http.NewRequest(http.MethodGet, at.String(), nil)
	if err != nil {
		return nil, err
	}
	extra := map[string]string{}
	_ = json.Unmarshal([]byte(headers), &extra)
	for name, value := range extra {
		if value != "" && !strings.ContainsAny(value, "\r\n") && len(value) < 1000 {
			request.Header.Set(name, value)
		}
	}
	web := client(patience, mozilla, dial)
	web.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > 8 {
			return errors.New("слишком много переадресаций")
		}
		if next.URL.Scheme != "https" && !isLoopback(next.URL.Hostname()) {
			return errors.New("провайдер переадресовал на незащищённый адрес")
		}
		if next.URL.Host != at.Host {
			for name := range extra {
				if !strings.EqualFold(name, "User-Agent") {
					next.Header.Del(name)
				}
			}
		}
		return nil
	}
	response, err := web.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return nil, &url.Error{Op: "Get", URL: at.Host, Err: err}
	}
	top := topOf(body)
	result := &answer{document: &document{}}
	result.readNotes(func(names ...string) string {
		for _, name := range names {
			if value := strings.TrimSpace(response.Header.Get(name)); value != "" {
				return value
			}
		}
		return noteIn(top, names)
	})
	says := func(name string) bool { return strings.EqualFold(strings.TrimSpace(response.Header.Get(name)), "true") }
	wantsDevice := says("x-hwid-not-supported") || bytes.Contains(body, []byte("HWID header required")) ||
		says("x-hwid-active") && response.StatusCode >= 400 && response.StatusCode < 500
	switch {
	case wantsDevice && extra["x-hwid"] == "":
		return result, errNeedsDevice
	case says("x-hwid-max-devices-reached") || bytes.Contains(body, []byte("Device limit reached")):
		return result, errDeviceLimit
	case says("x-hwid-blocked"):
		return result, errBlocked
	case wantsDevice:
		return result, errOtherDevice
	case response.StatusCode != http.StatusOK:
		return result, badStatus(response.StatusCode)
	}
	start := bytes.ToLower(bytes.TrimSpace(body[:min(len(body), 200)]))
	if bytes.HasPrefix(start, []byte("<!doctype html")) || bytes.HasPrefix(start, []byte("<html")) {
		return result, errWebPage
	}
	routing := result.Routing
	if result.document = readDocument(body); routing != nil {
		result.Routing = routing
	}
	if len(result.Servers) == 0 {
		result.Error = "В подписке нет серверов."
		if result.Problem != "" {
			result.Error = "В подписке нет подходящих серверов: " + result.Problem
		}
	}
	return result, nil
}

// topOf is where the notes may be. The whole answer may be packed in Base64.
func topOf(body []byte) string {
	const enough = 16 << 10
	top := string(bytes.TrimSpace(body[:min(len(body), enough)]))
	joined := strings.Join(strings.Fields(top), "")
	if len(body) > enough {
		joined = joined[:len(joined)/4*4] // whole groups of four, as the text goes on
	}
	if data, ok := fromBase64(joined); ok {
		return string(data)
	}
	return top
}

// noteIn finds a line "#name: value" at the beginning of the answer. Some providers cannot set headers.
func noteIn(top string, names []string) string {
	for _, line := range strings.SplitN(top, "\n", 30) {
		key, value, found := strings.Cut(strings.TrimLeft(strings.TrimSpace(line), "#/; "), ":")
		if found && slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(strings.TrimSpace(key), name) }) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var intervalForm = regexp.MustCompile(`^\+?(\d{1,9})\s*([hds]?)$`)

// hoursIn reads hours, or a number with the unit h, d or s.
func hoursIn(text string) int {
	form := intervalForm.FindStringSubmatch(strings.ToLower(strings.Trim(text, "\"' ")))
	if form == nil {
		return 0
	}
	count, _ := strconv.Atoi(form[1])
	switch {
	case count == 0:
		return 0
	case form[2] == "d":
		count = min(count, 366) * 24
	case form[2] == "s":
		count = max(count/3600, 1)
	}
	return min(count, 366*24)
}

func (a *answer) readNotes(note func(...string) string) {
	a.Title, a.Announce = plain(note("profile-title")), plain(note("announce", "notice"))
	a.Site, a.Support = webAddress(note("profile-web-page-url")), webAddress(note("support-url"))
	a.Interval = hoursIn(note("profile-update-interval", "x-profile-update-interval"))
	traffic := note("subscription-userinfo")
	a.HasNotes = a.Title+a.Announce+a.Site+a.Support+traffic != "" || a.Interval > 0
	for _, part := range strings.Split(traffic, ";") {
		key, value, _ := strings.Cut(part, "=")
		number, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || number < 0 {
			continue
		}
		switch strings.TrimSpace(key) {
		case "upload":
			a.Up = int64(number)
		case "download":
			a.Down = int64(number)
		case "total":
			a.Total = int64(number)
		case "expire":
			a.Expires = int64(number)
		}
	}
	if routing, err := readRouting(note("routing")); err == nil && routing != nil {
		a.Routing = routing
	}
}

func plain(text string) string {
	if packed, found := strings.CutPrefix(text, "base64:"); found {
		if data, ok := fromBase64(packed); ok {
			text = string(data)
		}
	}
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > 400 {
		text = string(runes[:400])
	}
	return text
}

func webAddress(text string) string {
	text = strings.TrimSpace(text)
	if at, err := url.Parse(text); err != nil || at.Host == "" || at.Scheme != "https" && at.Scheme != "http" {
		return ""
	}
	return text
}

// ProgressListener hears how much of a download is there. Returning false ends it.
type ProgressListener interface {
	Progress(done, total int64) bool
}

// Latest returns the tag of the latest release, and after a line break its SHA256SUMS. GitHub answers a request for a file of the latest
// release with the address of that release, which has the tag. Its API would say more, but it counts requests: behind one address of a VPN or
// of a mobile network others have used them up. After the repository gets another name GitHub leads to it from the old one, so only the host has to
// stay the same.
func (e *Engine) Latest(releases string, mozilla bool) (string, error) {
	return anyWay(e, func(dial dialFunc) (string, error) { return latest(releases, mozilla, dial) })
}

var releaseSums = regexp.MustCompile(`/download/(v?[0-9]+\.[0-9]+\.[0-9]+)/SHA256SUMS$`)

func latest(releases string, mozilla bool, dial dialFunc) (string, error) {
	tag := ""
	web := client(30*time.Second, mozilla, dial)
	web.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > 8 {
			return errors.New("слишком много переадресаций")
		}
		if first := via[0].URL; tag == "" && next.URL.Scheme == first.Scheme && next.URL.Host == first.Host {
			if found := releaseSums.FindStringSubmatch(next.URL.Path); found != nil {
				tag = found[1]
			}
		}
		return nil
	}
	response, err := web.Get(releases + "/latest/download/SHA256SUMS")
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ошибка %d", response.StatusCode)
	}
	if tag == "" {
		return "", errors.New("нет выпуска")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	return tag + "\n" + string(body), err
}

// Download saves a file only if its SHA-256 is the expected one.
func (e *Engine) Download(address, path, sha string, mozilla bool, listener ProgressListener) error {
	_, err := anyWay(e, func(dial dialFunc) (bool, error) { return true, download(address, path, sha, mozilla, dial, listener) })
	return err
}

func download(address, path, sha string, mozilla bool, dial dialFunc, listener ProgressListener) error {
	response, err := client(30*time.Minute, mozilla, dial).Get(address)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("ошибка %d", response.StatusCode)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	digest := sha256.New()
	err = copyWithProgress(io.MultiWriter(file, digest), response, listener)
	if closing := file.Close(); err == nil {
		err = closing
	}
	if err == nil && !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), sha) {
		err = errors.New("Файл повреждён при загрузке. Попробуйте ещё раз.")
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func copyWithProgress(to io.Writer, response *http.Response, listener ProgressListener) error {
	buffer := make([]byte, 128<<10)
	var done int64
	for {
		n, err := response.Body.Read(buffer)
		if n > 0 {
			if _, err := to.Write(buffer[:n]); err != nil {
				return err
			}
			done += int64(n)
			if listener != nil && !listener.Progress(done, response.ContentLength) {
				return errors.New("загрузка отменена")
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
