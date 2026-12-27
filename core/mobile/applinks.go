// FenOsa · 2026-12-27 · GPL-3.0

package mobile

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Links of apps: "Add to …" on the page of a provider. They carry the address of a subscription. The program for computers reads the same, see
// src/subscription/AppLinks.cpp.

type appLink struct {
	Address string `json:"address,omitempty"` // of the subscription; empty when the text is something else
	Name    string `json:"name,omitempty"`
	Problem string `json:"problem,omitempty"` // why the link is of no use
}

// OpenLink looks for the address of a subscription in what the user has pasted, as JSON.
func OpenLink(text string) string { return string(mustJSON(openLink(text))) }

var serverSchemes = []string{"vless", "vmess", "trojan", "ss", "hysteria2", "hy2", "hysteria", "hy", "tuic", "anytls", "socks", "socks5", "socks4", "socks4a",
	"http+proxy", "https+proxy", "naive+https", "wireguard", "wg"}

func openLink(text string) (link appLink) {
	text = strings.TrimSpace(text)
	scheme, rest, found := strings.Cut(text, "://")
	scheme = strings.ToLower(scheme)
	if !found || scheme == "" || rest == "" || strings.ContainsAny(text, "\n\r") {
		return
	}
	if scheme == "http" || scheme == "https" {
		if !strings.Contains(text, " ") {
			link.Address = text
		}
		return
	}
	if slices.Contains(serverSchemes, scheme) { // a server may be called "add" or "import" as well
		return
	}
	rest, fragment, _ := strings.Cut(rest, "#")
	end := strings.IndexAny(rest, "/?")
	if end < 0 {
		end = len(rest)
	}
	command, rest := strings.ToLower(rest[:end]), rest[end:]
	isOurs := scheme == "fenosa" || scheme == "throne"
	if !isOurs && regexp.MustCompile(`^crypt\d*$`).MatchString(command) {
		link.Problem = "Эта ссылка зашифрована для другого приложения, Feno не может её прочитать. Попросите у провайдера обычную ссылку на подписку."
		return
	}
	path := strings.TrimPrefix(rest, "/")
	query, hasQuery := strings.CutPrefix(path, "?")
	address, name := "", ""
	switch {
	case isOurs && command == "addsub":
		address, name = ownTarget(path)
	case isOurs:
		return
	case command == "add" || command == "import":
		if hasQuery {
			address, name = targetIn(query)
		} else if data, ok := fromBase64(path); ok && strings.HasPrefix(string(data), "{") {
			return // an outbound of sing-box
		} else {
			address = path
		}
	case command == "install-config" || command == "import-remote-profile" || command == "subscription":
		if hasQuery {
			address, name = targetIn(query)
		}
	default:
		return
	}
	if link.Address = usableAddress(address); link.Address == "" {
		link.Problem = "В этой ссылке нет адреса подписки. Попросите у провайдера обычную ссылку."
		return
	}
	if link.Name = name; name == "" {
		link.Name = strings.TrimSpace(unescape(fragment))
	}
	return
}

// ownTarget reads fenosa://addsub/<address>, or the address in Base64 with the name behind "#".
func ownTarget(payload string) (address, name string) {
	if isWeb(payload) {
		return payload, ""
	}
	packed, _, _ := strings.Cut(payload, "?")
	data, _ := fromBase64(unescape(packed))
	address, name, _ = strings.Cut(strings.TrimSpace(string(data)), "#")
	return address, strings.TrimSpace(unescape(name))
}

// targetIn: pages write the address in three ways, namely percent-encoded; as it is, at the end of the link, with its own "&"s; or as it is with
// "&name=…" after it. An address with a "?" before the first "&" is taken to own everything that follows.
func targetIn(query string) (address, name string) {
	at := urlParameter.FindStringSubmatchIndex(query)
	if at == nil {
		return "", ""
	}
	name = nameAmong(query[:at[0]])
	value := query[at[1]:]
	cut, question := strings.Index(value, "&"), strings.Index(value, "?")
	ownsTheRest := isWeb(value) && question >= 0 && question < cut
	address = value
	if cut >= 0 && !ownsTheRest {
		address = value[:cut]
		if name == "" {
			name = nameAmong(value[cut+1:])
		}
	}
	if !isWeb(value) {
		address = unescape(address)
	}
	return address, name
}

var urlParameter = regexp.MustCompile(`(?i)(^|&)url=`)

func nameAmong(parameters string) string {
	for _, parameter := range strings.Split(parameters, "&") {
		if hasPrefixFold(parameter, "name=") {
			if name := strings.TrimSpace(unescape(parameter[len("name="):])); name != "" {
				return name
			}
		}
	}
	return ""
}

func usableAddress(address string) string {
	if hasPrefixFold(address, "http%3a") || hasPrefixFold(address, "https%3a") {
		address = unescape(address)
	}
	address = strings.TrimSpace(address)
	if at, err := url.Parse(address); err != nil || at.Host == "" || !isWeb(address) || strings.Contains(address, " ") {
		return ""
	}
	return address
}

func isWeb(text string) bool {
	return hasPrefixFold(text, "http://") || hasPrefixFold(text, "https://")
}

func hasPrefixFold(text, beginning string) bool {
	return len(text) >= len(beginning) && strings.EqualFold(text[:len(beginning)], beginning)
}
