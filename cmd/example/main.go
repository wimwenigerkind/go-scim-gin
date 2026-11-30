package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	scim "github.com/wimwenigerkind/go-scim-gin"
)

const addr = "localhost:8080"

func main() {
	token := os.Getenv("SCIM_TOKEN")
	if token == "" {
		log.Fatal("SCIM_TOKEN is not set")
	}

	handler := scim.NewHandler(scim.Providers{Users: newMemoryUsers()}, token)
	r := gin.Default()
	handler.RegisterRoutes(r)
	log.Fatal(r.Run(addr))
}

type memoryUsers struct {
	mu    sync.Mutex
	users map[string]scim.User
}

func newMemoryUsers() *memoryUsers {
	return &memoryUsers{users: map[string]scim.User{}}
}

func (m *memoryUsers) ListUsers(_ context.Context, filter *scim.Filter) ([]scim.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var match func(scim.User) string
	if filter != nil {
		if filter.Operator != scim.FilterOperatorEqual {
			return nil, fmt.Errorf("only eq is supported: %w", scim.ErrUnsupportedFilter)
		}
		switch {
		case strings.EqualFold(filter.Field, "userName"):
			match = func(u scim.User) string { return u.UserName }
		case strings.EqualFold(filter.Field, "externalId"):
			match = func(u scim.User) string { return u.ExternalID }
		default:
			return nil, fmt.Errorf("cannot filter on %s: %w", filter.Field, scim.ErrUnsupportedFilter)
		}
	}

	users := []scim.User{}
	for _, u := range m.users {
		if match == nil || strings.EqualFold(match(u), filter.Value) {
			users = append(users, clone(u))
		}
	}
	return users, nil
}

func (m *memoryUsers) GetUser(_ context.Context, id string) (*scim.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	u, ok := m.users[id]
	if !ok {
		return nil, scim.ErrNotFound
	}
	u = clone(u)
	return &u, nil
}

func (m *memoryUsers) CreateUser(_ context.Context, user scim.User) (*scim.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, u := range m.users {
		if strings.EqualFold(u.UserName, user.UserName) {
			return nil, scim.ErrConflict
		}
	}

	now := time.Now().UTC()
	externalID := ""
	if user.CommonAttributes != nil {
		externalID = user.ExternalID
	}
	user.CommonAttributes = &scim.CommonAttributes{
		ID:         rand.Text(),
		ExternalID: externalID,
		Meta:       &scim.Meta{Created: &now, LastModified: &now},
	}
	m.users[user.ID] = user
	created := clone(user)
	return &created, nil
}

func (m *memoryUsers) PatchUser(_ context.Context, id string, ops []scim.PatchOperation) (*scim.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.users[id]
	if !ok {
		return nil, scim.ErrNotFound
	}
	user := clone(stored)
	if err := scim.ApplyPatch(&user, ops); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	user.Meta.LastModified = &now
	m.users[id] = user
	patched := clone(user)
	return &patched, nil
}

func (m *memoryUsers) ReplaceUser(_ context.Context, id string, user scim.User) (*scim.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.users[id]
	if !ok {
		return nil, scim.ErrNotFound
	}
	for otherID, u := range m.users {
		if otherID != id && strings.EqualFold(u.UserName, user.UserName) {
			return nil, scim.ErrConflict
		}
	}

	now := time.Now().UTC()
	user.ID = id
	user.Meta = &scim.Meta{Created: stored.Meta.Created, LastModified: &now}
	m.users[id] = user
	replaced := clone(user)
	return &replaced, nil
}

func (m *memoryUsers) DeleteUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.users[id]; !ok {
		return scim.ErrNotFound
	}
	delete(m.users, id)
	return nil
}

// clone copies the pointers the handler writes to, such as meta, so that a
// response never changes the stored user.
func clone(u scim.User) scim.User {
	if u.CommonAttributes != nil {
		common := *u.CommonAttributes
		if common.Meta != nil {
			meta := *common.Meta
			common.Meta = &meta
		}
		u.CommonAttributes = &common
	}
	return u
}
