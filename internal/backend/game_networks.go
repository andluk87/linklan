package backend

import (
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The directory and its join operation must agree, including after a block
// or deletion of the owner's device. Approval mode alone is never consent.
const visibleGameNetwork = `n.game_listed AND n.mode='approval' AND NOT n.blocked AND ` + activeOwner

// Keep this independent of model.Network: private metadata must never become
// public just because fields were added to the regular client response.
type gameNetwork struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`
	Members    int    `json:"members"`
	MaxMembers int    `json:"max_members"`
}

func (s *Server) gameNetworks(w http.ResponseWriter, r *http.Request) error {
	params, err := url.ParseQuery(r.URL.RawQuery)
	q := strings.TrimSpace(params.Get("q"))
	if err != nil || len(params["q"]) > 1 || len(q) > 100 || !utf8.ValidString(q) || strings.IndexFunc(q, unicode.IsControl) >= 0 {
		return bad("Некорректный запрос поиска")
	}
	// strpos treats %, _ and backslashes as literal characters.
	rows, err := s.db.Query(r.Context(), `
		SELECT n.id::text,n.name,n.mode,
		       (SELECT count(*) FROM network_members WHERE network_id=n.id AND status='approved'),
		       n.max_members
		FROM networks n
		WHERE `+visibleGameNetwork+` AND strpos(lower(n.name),lower($1))>0
		ORDER BY lower(n.name),n.id LIMIT 50`, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []gameNetwork{}
	for rows.Next() {
		var item gameNetwork
		if err = rows.Scan(&item.ID, &item.Name, &item.Mode, &item.Members, &item.MaxMembers); err != nil {
			return err
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	output(w, http.StatusOK, out)
	return nil
}
