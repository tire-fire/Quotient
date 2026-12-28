package checks

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"strings"

	ldap "github.com/go-ldap/ldap/v3"
)

type Ldap struct {
	Service
	Domain    string
	Encrypted bool
}

func (c Ldap) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		username, password, err := c.getCreds(teamID)
		if err != nil {
			checkResult.Error = "error getting creds"
			checkResult.Debug = err.Error()
			return checkResult
		}

		addr := checkAddress(c.Target, c.Port)
		var conn net.Conn
		if c.Encrypted {
			conn, err = dialTLSAttempt(ctx, addr, &tls.Config{ServerName: c.Target})
		} else {
			conn, err = dialAttempt(ctx, "tcp", addr)
		}
		if err != nil {
			checkResult.Error = "failed to connect"
			checkResult.Debug = "login " + username + " password " + password + " failed with error: " + err.Error()
			return checkResult
		}
		lconn := ldap.NewConn(conn, c.Encrypted)
		lconn.Start()
		defer func() {
			if err := lconn.Close(); err != nil {
				slog.Error("failed to close ldap connection", "error", err)
			}
		}()

		// Attempt to login
		splitDomain := strings.Split(c.Domain, ".")
		if len(splitDomain) != 2 {
			checkResult.Error = "Configured domain is not valid (needs to be domain and tld)"
			return checkResult
		}

		authString := fmt.Sprintf("%s@%s", username, c.Domain)
		err = lconn.Bind(authString, password)
		if err != nil {
			checkResult.Error = "login failed for " + username
			checkResult.Debug = "auth string " + authString + ", login " + username + " password " + password + " failed with error: " + err.Error()
			return checkResult
		}

		checkResult.Status = true
		checkResult.Debug = "login successful for username " + username + " password " + password
		return checkResult
	})
}

func (c *Ldap) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Ldap"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Port == 0 {
		c.Port = 636
	}
	if c.Display == "" {
		c.Display = "ldap"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}

	return nil
}
