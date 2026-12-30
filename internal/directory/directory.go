package directory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/users"
)

// Service checks logins against the enabled directories. It implements auth.External.
type Service struct {
	store *Store
	users *users.Repository
	log   *slog.Logger
}

func NewService(store *Store, repo *users.Repository, log *slog.Logger) *Service {
	return &Service{store: store, users: repo, log: log}
}

// refuse is an invalid-credentials answer that also tells the audit log why; the person only sees "invalid credentials".
func refuse(reason string) error { return fmt.Errorf("%w: %s", auth.ErrInvalidCredentials, reason) }

// Authenticate tries each enabled directory in turn. The first one that knows the person decides: a wrong password
// there is final, and a person who is in no mapped group is refused (nobody gets a role by default). With a realm, only
// that directory is asked.
func (s *Service) Authenticate(ctx context.Context, realm *int64, login, password string) (*users.User, error) {
	realms, mappings, err := s.store.Enabled(ctx)
	if err != nil {
		return nil, err
	}
	login = strings.TrimSpace(login)
	for i := range realms {
		r := &realms[i]
		if realm != nil && r.ID != *realm {
			continue
		}
		id, err := r.Authenticate(login, password)
		switch {
		case errors.Is(err, ErrUserNotFound):
			continue
		case errors.Is(err, ErrBadPassword):
			return nil, refuse("wrong password for directory " + r.Name)
		case err != nil:
			s.log.Warn("directory sign-in failed", "directory", r.Name, "error", err)
			return nil, refuse("directory " + r.Name + " unavailable")
		}
		role, access, ok := ResolveRole(id.Groups, mappings[r.ID])
		if !ok {
			return nil, refuse("not in a group mapped to a role (" + r.Name + ")")
		}
		u, err := s.users.UpsertExternal(ctx, r.ID, id.Login, id.DN, normAll(id.Groups), role, access)
		if err != nil {
			return nil, err
		}
		if !u.Active {
			return u, auth.ErrInactive
		}
		return u, nil
	}
	return nil, refuse("unknown user")
}
