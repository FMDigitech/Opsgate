package monitor

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	RuleDisable = "disable"
	RuleLevels  = "levels"
)

// ServiceRule hides services, or sets their levels, on every host that matches. The first one that matches wins.
type ServiceRule struct {
	ID     int64    `json:"id"`
	Action string   `json:"action"`
	Kind   string   `json:"kind"`
	Item   string   `json:"item"` // "/var", "nginx.service", "443"; * stands for anything
	Host   string   `json:"host"`
	Warn   *float64 `json:"warn"`
	Crit   *float64 `json:"crit"`
}

func (r *ServiceRule) validate() error {
	r.Item, r.Host = strings.TrimSpace(r.Item), strings.TrimSpace(r.Host)
	if r.Item == "" {
		r.Item = "*"
	}
	if r.Host == "" {
		r.Host = "*"
	}
	if len(r.Item) > 300 || len(r.Host) > 300 {
		return invalid("the name is too long")
	}
	switch r.Action {
	case RuleDisable:
		r.Warn, r.Crit = nil, nil
	case RuleLevels:
	default:
		return invalid("unknown action")
	}
	return validLevels(r.Warn, r.Crit)
}

func (s *Store) ServiceRules(ctx context.Context) ([]ServiceRule, error) {
	rows, err := s.db.Query(ctx, `SELECT id, action, kind, item, host, warn, crit FROM monitor_service_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ServiceRule])
	if list == nil {
		list = []ServiceRule{}
	}
	return list, err
}

// SaveServiceRule adds a rule, or changes the one with the same ID.
func (s *Store) SaveServiceRule(ctx context.Context, r *ServiceRule) error {
	if err := r.validate(); err != nil {
		return err
	}
	if r.ID == 0 {
		return mapErr(s.db.QueryRow(ctx, `INSERT INTO monitor_service_rules (action, kind, item, host, warn, crit)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, r.Action, r.Kind, r.Item, r.Host, r.Warn, r.Crit).Scan(&r.ID))
	}
	tag, err := s.db.Exec(ctx, `UPDATE monitor_service_rules SET action=$2, kind=$3, item=$4, host=$5, warn=$6, crit=$7 WHERE id=$1`,
		r.ID, r.Action, r.Kind, r.Item, r.Host, r.Warn, r.Crit)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return mapErr(err)
}

func (s *Store) DeleteServiceRule(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM monitor_service_rules WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
