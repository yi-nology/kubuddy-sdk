// Package sdkhttp shares HTTP defaults across REST and MCP.
package sdkhttp

import (
	"errors"
	"net/http"
	"strings"
)

const Version = "0.5.0"
const UserAgent = "kubuddy-sdk-go/" + Version

// SameOrigin prevents replaying login bodies, session identifiers and
// application headers on a redirect to another origin. Never change the
// caller's http.Client or override its own, stricter redirect policy.
func SameOrigin(hc *http.Client) *http.Client {
	clone := *hc
	check := hc.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 {
			return http.ErrUseLastResponse
		}
		switch via[0].Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			return http.ErrUseLastResponse
		}
		start := via[0].URL
		if req.URL.User != nil || req.URL.Scheme != start.Scheme || !strings.EqualFold(req.URL.Host, start.Host) {
			return http.ErrUseLastResponse
		}
		if check != nil {
			return check(req, via)
		}
		if len(via) >= 10 {
			return errors.New("sdk: stopped after 10 redirects")
		}
		return nil
	}
	return &clone
}
