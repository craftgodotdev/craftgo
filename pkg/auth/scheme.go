package auth

import (
	"errors"
	"net/http"
	"strings"
)

// Verifier checks the credential of one [Scheme]. It returns the caller the credential names, nil
// when it names none, or the error that refuses the request; it is not called for a request that has
// no credential.
type Verifier func(r *http.Request, credential string) (any, error)

// BasicVerifier is [Verifier] for the username and password of an Authorization: Basic header,
// either of which may be empty.
type BasicVerifier func(r *http.Request, username, password string) (any, error)

// Scheme is where a credential rides and what checks it: a [Requirement] that refuses a request
// without the credential with [ErrMissing]. One built with a nil verifier refuses every request.
type Scheme struct {
	challenge string                             // what a 401 asks a client for, if anything
	verify    func(r *http.Request) (any, error) // nil for a scheme without a verifier
}

// The challenges of the schemes that ride in the Authorization header.
const (
	bearerChallenge = "Bearer"
	basicChallenge  = `Basic realm="api", charset="UTF-8"`
)

// errNoVerifier refuses every request of a [Scheme] built with a nil verifier.
var errNoVerifier = errors.New("auth: a scheme of the route has a nil verifier")

// Bearer is the scheme of the token in an Authorization: Bearer header. A header of another scheme
// counts as no credential.
func Bearer(v Verifier) Scheme {
	return newScheme(bearerChallenge, v, func(r *http.Request) string {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			return ""
		}
		return strings.TrimSpace(token)
	})
}

// Basic is the scheme of the username and password in an Authorization: Basic header.
func Basic(v BasicVerifier) Scheme {
	s := Scheme{challenge: basicChallenge}
	if v != nil {
		s.verify = func(r *http.Request) (any, error) {
			username, password, ok := r.BasicAuth()
			if !ok {
				return nil, ErrMissing
			}
			return v(r, username, password)
		}
	}
	return s
}

// Header is the scheme of a credential in the header called name.
func Header(name string, v Verifier) Scheme {
	return newScheme("", v, func(r *http.Request) string { return r.Header.Get(name) })
}

// Query is the scheme of a credential in the query parameter called name.
func Query(name string, v Verifier) Scheme {
	return newScheme("", v, func(r *http.Request) string { return r.URL.Query().Get(name) })
}

// Cookie is the scheme of a credential in the cookie called name.
func Cookie(name string, v Verifier) Scheme {
	return newScheme("", v, func(r *http.Request) string {
		c, err := r.Cookie(name)
		if err != nil {
			return ""
		}
		return c.Value
	})
}

// newScheme returns the scheme of the credential read returns, "" for a request without one.
func newScheme(challenge string, v Verifier, read func(r *http.Request) string) Scheme {
	s := Scheme{challenge: challenge}
	if v != nil {
		s.verify = func(r *http.Request) (any, error) {
			credential := read(r)
			if credential == "" {
				return nil, ErrMissing
			}
			return v(r, credential)
		}
	}
	return s
}

func (s Scheme) check(p progress) (progress, []string, error) {
	if s.verify == nil {
		return p, s.challenges(), errNoVerifier
	}
	caller, err := s.verify(p.r)
	if err != nil {
		return p, s.refused(err), err
	}
	return p.name(caller), nil, nil
}

func (s Scheme) challenges() []string {
	if s.challenge == "" {
		return nil
	}
	return []string{s.challenge}
}

// refused returns the challenges for a request the scheme refused with err, which for a bearer token
// say what is wrong with it, as RFC 6750 has it.
func (s Scheme) refused(err error) []string {
	switch {
	case s.challenge != bearerChallenge || errors.Is(err, ErrMissing):
		return s.challenges()
	case errors.Is(err, ErrExpired):
		return []string{bearerChallenge + ` error="invalid_token", error_description="the token expired"`}
	default:
		return []string{bearerChallenge + ` error="invalid_token"`}
	}
}
