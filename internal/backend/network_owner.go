package backend

import (
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"linklan/internal/auth"
)

const activeOwner = `EXISTS (
	SELECT 1 FROM network_members m JOIN devices d ON d.id=m.device_id JOIN users u ON u.id=d.user_id
	WHERE m.network_id=n.id AND m.status='approved' AND d.user_id=n.owner_id AND NOT d.blocked AND NOT u.blocked
)`

// Enforce the owner and administrator restrictions in the UPDATE itself.
// Ownership or access mode may have changed since the client loaded its list.
const editableNetwork = `n.id=$1 AND n.owner_id=$2 AND NOT n.blocked AND ` + activeOwner

func (s *Server) updateOwnedNetwork(r *http.Request, query string, value any, action string) error {
	ctx, id, uid := r.Context(), r.PathValue("id"), who(r).User.ID
	if err := validID(id); err != nil {
		return err
	}
	result, err := s.db.Exec(ctx, query, id, uid, value)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "networks_name" {
			return conflict("Название сети занято")
		}
		return err
	}
	if result.RowsAffected() == 0 {
		return forbidden()
	}
	s.audit(ctx, uid, action, id)
	s.event(ctx, id, "", "network_updated")
	return nil
}

func (s *Server) setNetworkListing(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Listed *bool `json:"game_listed"`
	}
	if err := decode(w, r, &b); err != nil {
		return err
	}
	if b.Listed == nil {
		return bad("Укажите режим публикации")
	}
	action := "network_unlisted"
	if *b.Listed {
		action = "network_listed"
	}
	const query = `UPDATE networks n SET game_listed=$3 WHERE ` + editableNetwork + ` AND n.mode='approval'`
	if err := s.updateOwnedNetwork(r, query, *b.Listed, action); err != nil {
		return err
	}
	output(w, http.StatusOK, b)
	return nil
}

func (s *Server) renameNetwork(w http.ResponseWriter, r *http.Request) error {
	var b struct{ Name string }
	if err := decode(w, r, &b); err != nil {
		return err
	}
	name := strings.TrimSpace(b.Name)
	if len(name) < 1 || len(name) > 100 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return bad("Имя сети должно занимать от 1 до 100 байт")
	}
	const query = `UPDATE networks n SET name=$3 WHERE ` + editableNetwork
	if err := s.updateOwnedNetwork(r, query, name, "network_renamed"); err != nil {
		return err
	}
	output(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}

func (s *Server) changeNetworkPassword(w http.ResponseWriter, r *http.Request) error {
	var b struct{ Password string }
	if err := decode(w, r, &b); err != nil {
		return err
	}
	// Reject non-owners before spending a password hashing slot.
	if err := s.member(r.Context(), who(r).User.ID, r.PathValue("id"), true); err != nil {
		return err
	}
	done, err := s.passwordSlot(r.Context())
	if err != nil {
		return err
	}
	hash, err := auth.Password(b.Password)
	done()
	if err != nil {
		return bad("Пароль сети: 12–256 байт")
	}
	const query = `UPDATE networks n SET password_hash=$3 WHERE ` + editableNetwork + ` AND n.mode='password'`
	if err := s.updateOwnedNetwork(r, query, hash, "network_password_changed"); err != nil {
		return err
	}
	output(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}
