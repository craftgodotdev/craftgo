// Package store holds the users, partners and orders of the shop in memory. The logic and
// internal/security reach it through these methods only, so a database takes its place here.
package store

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"slices"
	"strconv"
	"sync"

	"github.com/craftgodotdev/craftgo/pkg/auth"

	"github.com/craftgodotdev/craftgo/example/auth/internal/types/account"
	"github.com/craftgodotdev/craftgo/example/auth/internal/types/orders"
	"github.com/craftgodotdev/craftgo/example/auth/internal/types/shared"
)

// User is someone who signs in with a password.
type User struct {
	ID    string
	Email string
	Role  account.Role

	salt, passwordHash []byte
}

// Store is the data of the shop; it is safe for concurrent use.
type Store struct {
	users    map[string]User   // by email
	partners map[string]string // the partner's name by the hash of its key

	mu     sync.Mutex
	orders []orders.Order
	lastID int
}

// New returns a store with an admin, a seller and a partner, whose passwords and key the README lists.
func New() *Store {
	s := &Store{
		users: map[string]User{},
		// The hash of "acme-key-1f6b0c52": a leaked table gives no key away.
		partners: map[string]string{"aeb8c5b75aa6137e8937846dac50a71fae44b55cb7b005c30e30ffbbd131661a": "acme"},
	}
	s.addUser("ada", "ada@shop.test", "admin-password", account.RoleAdmin)
	s.addUser("sam", "sam@shop.test", "seller-password", account.RoleSeller)
	return s
}

func (s *Store) addUser(id, email, password string, role account.Role) {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	s.users[email] = User{ID: id, Email: email, Role: role, salt: salt, passwordHash: hashPassword(password, salt)}
}

// hashPassword is slow on purpose; auth.HashKey is for random keys, which need no slow hash.
func hashPassword(password string, salt []byte) []byte {
	hash, err := pbkdf2.Key(sha256.New, password, salt, 600_000, 32)
	if err != nil {
		panic(err) // only a key length PBKDF2 cannot make
	}
	return hash
}

// CheckPassword returns the user with email when password is theirs.
func (s *Store) CheckPassword(email, password string) (User, bool) {
	// An unknown email costs the same hash, so the time does not tell which emails exist.
	u := s.users[email]
	hash := hashPassword(password, u.salt)
	return u, subtle.ConstantTimeCompare(hash, u.passwordHash) == 1
}

// FindPartner returns the name of the partner key belongs to.
func (s *Store) FindPartner(key string) (name string, ok bool) {
	name, ok = s.partners[auth.HashKey(key)]
	return name, ok
}

// PlaceOrder adds an order of the caller placedBy.
func (s *Store) PlaceOrder(placedBy, sku string, quantity int) orders.Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastID++
	o := orders.Order{
		ID:       shared.ID(strconv.Itoa(s.lastID)),
		Sku:      sku,
		Quantity: quantity,
		Status:   "placed",
		PlacedBy: placedBy,
	}
	s.orders = append(s.orders, o)
	return o
}

// Orders returns the orders keep accepts, oldest first.
func (s *Store) Orders(keep func(orders.Order) bool) []orders.Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.orders), func(o orders.Order) bool { return !keep(o) })
}

// Order returns the order called id.
func (s *Store) Order(id shared.ID) (orders.Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(id); i >= 0 {
		return s.orders[i], true
	}
	return orders.Order{}, false
}

// SetStatus gives the order called id a status, and returns it.
func (s *Store) SetStatus(id shared.ID, status string) (orders.Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return orders.Order{}, false
	}
	s.orders[i].Status = status
	return s.orders[i], true
}

// DeleteOrder deletes the order called id; ok is false when there is none.
func (s *Store) DeleteOrder(id shared.ID) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return false
	}
	s.orders = slices.Delete(s.orders, i, i+1)
	return true
}

func (s *Store) index(id shared.ID) int {
	return slices.IndexFunc(s.orders, func(o orders.Order) bool { return o.ID == id })
}
