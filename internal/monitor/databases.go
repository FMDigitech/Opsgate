package monitor

// Databases that the agent of a host asks for their state. The password is stored encrypted and goes to that agent only.

import (
	"context"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

type Database struct {
	ID          int64  `json:"id"`
	TargetID    int64  `json:"target_id"`
	Name        string `json:"name"` // part of the key of its services: it cannot change
	Engine      string `json:"engine"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"` // only on its way in
	PasswordSet bool   `json:"password_set"`
	DBName      string `json:"dbname"`
	TLS         bool   `json:"tls"`
}

var (
	reDBName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,59}$`)
	reDBHost = regexp.MustCompile(`^([A-Za-z0-9._:-]{1,253}|/[A-Za-z0-9._/-]{1,200})$`)
)

func validateDatabase(d *Database) error {
	d.Name, d.Host, d.Username, d.DBName = strings.TrimSpace(d.Name), strings.TrimSpace(d.Host), strings.TrimSpace(d.Username), strings.TrimSpace(d.DBName)
	if !reDBName.MatchString(d.Name) {
		return invalid("the name can have letters, digits, dots, dashes and underscores, 60 at most")
	}
	if d.Host == "" {
		d.Host = "127.0.0.1"
	}
	if !reDBHost.MatchString(d.Host) {
		return invalid("the address must be a hostname, an IP address or the path of a Unix socket")
	}
	switch d.Engine {
	case agentapi.PostgreSQL:
		if d.Port == 0 {
			d.Port = 5432
		}
		if d.DBName == "" {
			d.DBName = "postgres"
		}
	case agentapi.MySQL:
		if d.Port == 0 {
			d.Port = 3306
		}
	default:
		return invalid("the database must be postgres or mysql")
	}
	if d.Port < 1 || d.Port > 65535 {
		return invalid("the port must be 1-65535")
	}
	if d.Username == "" || len(d.Username) > 100 || len(d.DBName) > 100 || len(d.Password) > 500 || strings.ContainsAny(d.Username+d.DBName+d.Password, "\x00\r\n") {
		return invalid("user is required, and user, database and password must be plain text")
	}
	return nil
}

func (s *Store) Databases(ctx context.Context, targetID int64) ([]Database, error) {
	rows, err := s.db.Query(ctx, `SELECT id, target_id, name, engine, host, port, username, '', secret <> '', dbname, tls
		FROM monitor_databases WHERE target_id = $1 ORDER BY name`, targetID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Database])
	if list == nil {
		list = []Database{}
	}
	return list, err
}

// SaveDatabase adds a database (no id) or changes one. secure tells whether the agent reaches OpsGate safely.
func (s *Store) SaveDatabase(ctx context.Context, d *Database, secure bool) error {
	if err := validateDatabase(d); err != nil {
		return err
	}
	if d.Password != "" && !secure {
		return invalid("a password is sent to the agent only over HTTPS: give this host the https address of OpsGate, then run a new install command on it")
	}
	sealed, err := s.sealSecret(d.Password)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if d.ID == 0 {
		if err := tx.QueryRow(ctx, `INSERT INTO monitor_databases (target_id, name, engine, host, port, username, secret, dbname, tls)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
			d.TargetID, d.Name, d.Engine, d.Host, d.Port, d.Username, sealed, d.DBName, d.TLS).Scan(&d.ID); err != nil {
			return mapErr(err)
		}
		// Whoever adds a database wants it watched: no need to accept it once more.
		if _, err := tx.Exec(ctx, `INSERT INTO monitor_services (target_id, key, kind, name, phase)
			SELECT $1, kind || ':' || $2::text, kind, title || $2::text, 'monitored'
			FROM (VALUES ('db', 'Database '), ('dbconn', 'Connections of ')) AS k (kind, title)
			ON CONFLICT (target_id, key) DO UPDATE SET phase = 'monitored'`, d.TargetID, d.Name); err != nil {
			return mapErr(err)
		}
	} else {
		var host, old string
		var port int
		if err := tx.QueryRow(ctx, `SELECT host, port, secret, name FROM monitor_databases WHERE id = $1 AND target_id = $2 FOR UPDATE`,
			d.ID, d.TargetID).Scan(&host, &port, &old, &d.Name); err != nil {
			return mapErr(err)
		}
		if sealed == "" {
			if old != "" && (host != d.Host || port != d.Port) { // else a stored password could be sent to another server
				return invalid("enter the password again to use it at another address")
			}
			sealed = old
		}
		if _, err := tx.Exec(ctx, `UPDATE monitor_databases SET engine=$2, host=$3, port=$4, username=$5, secret=$6, dbname=$7, tls=$8 WHERE id=$1`,
			d.ID, d.Engine, d.Host, d.Port, d.Username, sealed, d.DBName, d.TLS); err != nil {
			return mapErr(err)
		}
	}
	d.Password, d.PasswordSet = "", sealed != ""
	return tx.Commit(ctx)
}

// DeleteDatabase forgets a database and its services.
func (s *Store) DeleteDatabase(ctx context.Context, targetID, id int64) (name string, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `DELETE FROM monitor_databases WHERE id = $1 AND target_id = $2 RETURNING name`, id, targetID).Scan(&name); err != nil {
		return "", mapErr(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM monitor_services WHERE target_id = $1 AND key = ANY($2)`, targetID,
		[]string{"db:" + name, "dbconn:" + name, "dblag:" + name}); err != nil {
		return "", mapErr(err)
	}
	return name, tx.Commit(ctx)
}

// agentDatabases is the list for the agent. Those with a password are left out when the way is not safe.
func (s *Store) agentDatabases(ctx context.Context, targetID int64, secure bool) ([]agentapi.Database, error) {
	rows, err := s.db.Query(ctx, `SELECT name, engine, host, port, username, secret, dbname, tls FROM monitor_databases
		WHERE target_id = $1 AND (secret = '' OR $2) ORDER BY name`, targetID, secure)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[agentapi.Database])
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Password, err = s.openSecret(list[i].Password); err != nil {
			return nil, err
		}
	}
	return list, nil
}
