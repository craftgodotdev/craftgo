package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// The refusals of this package, which [errors.Is] tells apart. An error that wraps one is answered
// as it is, 401 {"message":"unauthorized"} or 403 {"message":"forbidden"}, its own text kept off the
// wire.
var (
	// ErrMissing refuses a request without a credential, 401.
	ErrMissing server.StatusError = refusal{http.StatusUnauthorized, "auth: the request has no credential"}
	// ErrInvalid refuses a credential that is wrong, 401.
	ErrInvalid server.StatusError = refusal{http.StatusUnauthorized, "auth: the credential is not valid"}
	// ErrExpired refuses a credential that was right until it expired, 401.
	ErrExpired server.StatusError = refusal{http.StatusUnauthorized, "auth: the credential has expired"}
	// ErrForbidden refuses a caller who may not do what the request asks, 403.
	ErrForbidden server.StatusError = refusal{http.StatusForbidden, "auth: the caller is not allowed"}
)

// refusal is the type of [ErrMissing] and its neighbours.
type refusal struct {
	status int
	text   string
}

func (e refusal) Error() string   { return e.text }
func (e refusal) HTTPStatus() int { return e.status }

// MarshalJSON encodes the {"message"} envelope of a framework error.
func (e refusal) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"message": strings.ToLower(http.StatusText(e.status))})
}

// FailureHandler renders a request [Require] refused; see [SetHandleFailure].
type FailureHandler func(w http.ResponseWriter, r *http.Request, err error)

var failure atomic.Pointer[FailureHandler]

func init() { SetHandleFailure(nil) }

// SetHandleFailure installs h, process-wide and safe while serving, for each request [Require]
// refuses. r carries the caller when a verifier had named one, and w the WWW-Authenticate of a 401.
// nil restores the default, [server.WriteError].
func SetHandleFailure(h FailureHandler) {
	if h == nil {
		h = server.WriteError
	}
	failure.Store(&h)
}

// refuse hands err to the [SetHandleFailure] handler, each of challenges set once when err is a 401.
func refuse(w http.ResponseWriter, r *http.Request, challenges []string, err error) {
	if se, ok := errors.AsType[server.StatusError](err); ok && se.HTTPStatus() == http.StatusUnauthorized {
		for i, c := range challenges {
			if !slices.Contains(challenges[:i], c) {
				w.Header().Add("WWW-Authenticate", c)
			}
		}
	}
	(*failure.Load())(w, r, err)
}
