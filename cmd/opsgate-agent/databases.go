package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

// dbStatus is what a database says of itself. lag is empty for one that replicates from nobody.
type dbStatus struct {
	version    string
	conns, max int64
	lag        string // seconds, "stopped" or "denied"
}

const dbTimeout = 10 * time.Second

// databases asks all the databases at once, so that one that hangs does not hold up the others: one line each.
func databases(ctx context.Context, list []agentapi.Database) string {
	lines := make([]string, len(list))
	var wg sync.WaitGroup
	for i, db := range list {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, dbTimeout)
			defer cancel()
			var st dbStatus
			err := errors.New("this agent does not know this kind of database")
			switch db.Engine {
			case agentapi.PostgreSQL:
				st, err = askPostgres(ctx, db)
			case agentapi.MySQL:
				st, err = askMySQL(ctx, db)
			}
			state, text := "up", st.version
			if err != nil {
				// pgx puts one attempt on each line, with and without TLS: the last one says enough.
				all := strings.Split(strings.TrimSpace(err.Error()), "\n")
				state, text = "down", all[len(all)-1]
			}
			lines[i] = strings.Join([]string{db.Name, db.Engine, state, strings.Join(strings.Fields(text), " "), fmt.Sprint(st.conns), fmt.Sprint(st.max), st.lag}, "\t")
		})
	}
	wg.Wait()
	return strings.Join(lines, "\n")
}

func askPostgres(ctx context.Context, db agentapi.Database) (st dbStatus, err error) {
	mode := "prefer"
	if db.TLS {
		mode = "verify-full"
	}
	var dsn strings.Builder
	for _, kv := range [][2]string{{"host", db.Host}, {"port", strconv.Itoa(db.Port)}, {"user", db.User}, {"password", db.Password},
		{"dbname", db.DBName}, {"sslmode", mode}, {"application_name", "opsgate-agent"}} {
		if kv[1] != "" {
			fmt.Fprintf(&dsn, "%s='%s' ", kv[0], strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(kv[1]))
		}
	}
	cfg, err := pgx.ParseConfig(dsn.String())
	if err != nil {
		return st, errors.New("the connection settings are not valid") // the error may quote them
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return st, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	// Any user may read all this. An idle primary sends nothing to replay: a replica is behind only if it has something
	// left to replay, or if it no longer receives.
	var lag *float64
	err = conn.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('max_connections')::bigint,
		(SELECT COALESCE(sum(numbackends), 0)::bigint FROM pg_stat_database),
		CASE WHEN NOT pg_is_in_recovery() THEN NULL
		     WHEN EXISTS (SELECT 1 FROM pg_stat_wal_receiver) AND pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn() THEN 0
		     ELSE COALESCE(extract(epoch FROM now() - pg_last_xact_replay_timestamp()), -1) END::float8`).Scan(&st.version, &st.max, &st.conns, &lag)
	switch {
	case lag == nil:
	case *lag == -1: // a replica that has never received anything
		st.lag = "stopped"
	default:
		st.lag = strconv.FormatFloat(math.Max(0, math.Round(*lag)), 'f', 0, 64)
	}
	return st, err
}

func askMySQL(ctx context.Context, db agentapi.Database) (st dbStatus, err error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = db.User, db.Password, db.DBName
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(db.Host, strconv.Itoa(db.Port))
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = dbTimeout, dbTimeout, dbTimeout
	cfg.TLSConfig = "preferred"
	if db.TLS {
		cfg.TLSConfig = "true"
	}
	if strings.HasPrefix(db.Host, "/") {
		cfg.Net, cfg.Addr, cfg.TLSConfig = "unix", db.Host, "false"
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return st, errors.New("the connection settings are not valid")
	}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := pool.QueryRowContext(ctx, `SELECT @@version, @@max_connections`).Scan(&st.version, &st.max); err != nil {
		return st, err
	}
	var name string
	if err := pool.QueryRowContext(ctx, `SHOW GLOBAL STATUS LIKE 'Threads_connected'`).Scan(&name, &st.conns); err != nil {
		return st, err
	}
	st.lag, err = mysqlLag(ctx, pool)
	return st, err
}

func mysqlLag(ctx context.Context, pool *sql.DB) (string, error) {
	rows, err := pool.QueryContext(ctx, `SHOW REPLICA STATUS`)
	var no *mysql.MySQLError
	if errors.As(err, &no) && no.Number == 1064 { // before MySQL 8.0.22 and MariaDB 10.5
		rows, err = pool.QueryContext(ctx, `SHOW SLAVE STATUS`)
	}
	if errors.As(err, &no) { // the right to see this is a separate one; the rest stands
		return "denied", nil
	}
	if err != nil {
		return "", err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	worst := ""
	for rows.Next() { // one row for each source
		vals, ptrs := make([]sql.NullString, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return "", err
		}
		for i, col := range cols {
			if col != "Seconds_Behind_Source" && col != "Seconds_Behind_Master" {
				continue
			}
			if !vals[i].Valid {
				return "stopped", nil
			}
			old, _ := strconv.Atoi(worst)
			if n, err := strconv.Atoi(vals[i].String); err == nil && (worst == "" || n > old) {
				worst = strconv.Itoa(n)
			}
		}
	}
	return worst, rows.Err()
}
