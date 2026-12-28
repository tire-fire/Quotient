package checks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

type Sql struct {
	Service
	Kind  string
	Query []queryData
}

type queryData struct {
	UseRegex bool
	Command  string `toml:",omitempty"`
	Database string `toml:",omitempty"`
	Output   string `toml:",omitempty"`
}

func (c Sql) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		username, password, err := c.getCreds(teamID)
		if err != nil {
			checkResult.Error = "error getting creds"
			checkResult.Debug = err.Error()
			return checkResult
		}

		// Select a random query
		// If no queries defined, just use empty query
		var q queryData
		if len(c.Query) != 0 {
			q = c.Query[rand.Intn(len(c.Query))] // #nosec G404 -- non-crypto selection of query to test
		}

		// Open the DB handle
		addr := checkAddress(c.Target, c.Port)
		db, err := openCheckDB(ctx, c.Kind, fmt.Sprintf("%s:%s@tcp(%s)/%s", username, password, addr, q.Database))
		if err != nil {
			checkResult.Error = "creating db handle failed"
			checkResult.Debug = "error: " + err.Error() + ", creds " + username + ":" + password
			return checkResult
		}
		defer func() {
			if err := db.Close(); err != nil {
				slog.Error("failed to close sql database", "error", err)
			}
		}()

		// Check DB connection
		err = db.PingContext(ctx)
		if err != nil {
			checkResult.Error = "db connection or login failed"
			checkResult.Debug = err.Error()
			return checkResult
		}

		// If no query command to run, return success
		if len(c.Query) == 0 || q.Command == "" {
			checkResult.Debug = "no query command specified, only checking connection. creds used were " + username + ":" + password
			checkResult.Status = true
			return checkResult
		}

		// Query the DB
		var rows *sql.Rows
		rows, err = db.QueryContext(ctx, q.Command)
		if err != nil {
			checkResult.Error = "could not query db with command " + q.Command
			checkResult.Debug = err.Error()
			return checkResult
		}
		defer func() {
			if err := rows.Close(); err != nil {
				slog.Error("failed to close sql rows", "error", err)
			}
		}()

		// If no output to check, return success
		if q.Output == "" {
			checkResult.Debug = "ran query sucessfully and no output to check against. creds used were " + username + ":" + password
			checkResult.Status = true
			return checkResult
		}

		// Check the rows
		re := regexp.MustCompile(q.Output)
		cols, err := rows.Columns()
		if err != nil {
			// handle error
			checkResult.Error = "could not get sql columns"
			checkResult.Debug = err.Error()
			return checkResult
		}

		// Make a slice for the values
		row := make([][]byte, len(cols))
		rowPtr := make([]any, len(cols))
		for i := range row {
			rowPtr[i] = &row[i]
		}

		for rows.Next() {
			// Grab a value
			err := rows.Scan(rowPtr...)
			if err != nil {
				checkResult.Error = "could not get row values"
				checkResult.Debug = err.Error()
				return checkResult
			}

			// TODO: by default we check against the first column
			// Check the regex match
			if q.UseRegex {
				if re.Match(row[0]) {
					checkResult.Status = true
					checkResult.Debug = "found regex match: " + string(row[0]) + ". creds used were " + username + ":" + password
					return checkResult
				}
				// Check the direct string match
			} else {
				if strings.TrimSpace(string(row[0])) == q.Output {
					checkResult.Status = true
					checkResult.Debug = "found exact string match: " + string(row[0]) + ". creds used were " + username + ":" + password
					return checkResult
				}
			}
		}

		// Check for error in the rows
		if rows.Err() != nil {
			checkResult.Error = "sql rows experienced an error"
			checkResult.Debug = rows.Err().Error()
			return checkResult
		}

		// No matches found
		checkResult.Debug = "no matching output found for query. creds used were " + username + ":" + password
		return checkResult
	})
}

// SQL operations use the context for driver cancellation; the owned socket also
// bounds I/O during startup and cleanup, where not every driver uses that context.
const mysqlAttemptNetwork = "quotient-check-tcp"

func init() {
	mysql.RegisterDialContext(mysqlAttemptNetwork, func(ctx context.Context, addr string) (net.Conn, error) {
		return dialBound(ctx, ctx.Value(mysqlAttemptKey{}).(context.Context), "tcp", addr)
	})
}

func openCheckDB(ctx context.Context, kind, dsn string) (*sql.DB, error) {
	switch kind {
	case "mysql":
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return nil, err
		}
		cfg.Net = mysqlAttemptNetwork
		connector, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, err
		}
		return sql.OpenDB(mysqlAttemptConnector{Connector: connector, lifetime: ctx}), nil
	case "postgres":
		connector, err := pq.NewConnector(dsn)
		if err != nil {
			return nil, err
		}
		connector.Dialer(sqlAttemptDialer{ctx})
		return sql.OpenDB(connector), nil
	default:
		return sql.Open(kind, dsn)
	}
}

type mysqlAttemptKey struct{}

type mysqlAttemptConnector struct {
	driver.Connector
	lifetime context.Context
}

func (c mysqlAttemptConnector) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	return c.Connector.Connect(context.WithValue(ctx, mysqlAttemptKey{}, c.lifetime))
}

type sqlAttemptDialer struct{ lifetime context.Context }

func (d sqlAttemptDialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(d.lifetime, network, address)
}

func (d sqlAttemptDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(d.lifetime, timeout)
	defer cancel()
	return d.DialContext(ctx, network, address)
}

func (d sqlAttemptDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(d.lifetime, cancel)
	defer stop()
	return dialBound(ctx, d.lifetime, network, address)
}

func (c *Sql) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Sql"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "sql"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Kind == "" {
		c.Kind = "mysql"
	}
	if c.Port == 0 {
		c.Port = 3306
	}
	for _, q := range c.Query {
		if q.UseRegex {
			regexp.MustCompile(q.Output)
		}
	}
	return nil
}
