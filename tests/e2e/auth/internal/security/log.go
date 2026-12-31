package security

import (
	"slices"
	"sync"

	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/types/auth"
)

// Log records what the guards ask of the fixture's checks, in order.
type Log struct {
	mu     sync.Mutex
	checks []string
	roles  [][]auth.Role
}

// check records that the verifier of scheme got a credential.
func (l *Log) check(scheme string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checks = append(l.checks, scheme)
}

// ask records one question about a list of roles.
func (l *Log) ask(roles []auth.Role) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.roles = append(l.roles, slices.Clone(roles))
}

// Take returns what was recorded since the last call: the schemes whose verifier ran, and the role
// lists asked about.
func (l *Log) Take() (checks []string, roles [][]auth.Role) {
	l.mu.Lock()
	defer l.mu.Unlock()
	checks, roles, l.checks, l.roles = l.checks, l.roles, nil, nil
	return checks, roles
}
