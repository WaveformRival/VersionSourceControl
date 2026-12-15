package httpapi

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// version is the X.Y.Z of a semantic version. A pre-release or build suffix
// is accepted and ignored: a development build "1.0.0-dev" is a 1.0.0.
type version struct{ major, minor, patch int }

var semverPattern = regexp.MustCompile(`^(\d{1,9})\.(\d{1,9})\.(\d{1,9})(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

func parseVersion(s string) (version, bool) {
	m := semverPattern.FindStringSubmatch(s)
	if m == nil {
		return version{}, false
	}
	var n [3]int
	for i := range n {
		v, err := strconv.Atoi(m[i+1])
		if err != nil {
			return version{}, false
		}
		n[i] = v
	}
	return version{n[0], n[1], n[2]}, true
}

func (v version) less(o version) bool {
	switch {
	case v.major != o.major:
		return v.major < o.major
	case v.minor != o.minor:
		return v.minor < o.minor
	default:
		return v.patch < o.patch
	}
}

// parseClientHeader reads "avcs-agent/1.2.3 windows": a product, a slash, a
// semantic version, and optional words after a space.
func parseClientHeader(h string) (version, bool) {
	token, _, _ := strings.Cut(strings.TrimSpace(h), " ")
	product, ver, found := strings.Cut(token, "/")
	if !found || product == "" {
		return version{}, false
	}
	return parseVersion(ver)
}

// checkClientVersion rejects a client older than min_client_version with 426
// CLIENT_TOO_OLD (03 §1). A request without the header is let through: it is
// not an agent (a monitor, curl); a header that cannot be read is a mistake of
// the client and gets 400.
func (s *Server) checkClientVersion(r *http.Request) error {
	h := r.Header.Get(api.HeaderClient)
	if h == "" {
		return nil
	}
	got, ok := parseClientHeader(h)
	if !ok {
		return apierr.NewValidationFailed(api.HeaderClient, "ожидается формат «avcs-agent/1.2.3 windows»")
	}
	minVersion := s.d.Config.Server.MinClientVersion
	want, ok := parseVersion(minVersion)
	if !ok {
		// The configuration is validated at the start, so this does not happen.
		return nil
	}
	if got.less(want) {
		return apierr.NewClientTooOld(minVersion)
	}
	return nil
}
