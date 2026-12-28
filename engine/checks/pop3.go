package checks

import (
	"context"
	"net"
	"github.com/knadh/go-pop3"
)

type Pop3 struct {
	Service
	Domain    string
	Encrypted bool
}

func (c Pop3) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		var socket net.Conn
		defer func() {
			if socket != nil {
				_ = socket.Close()
			}
		}()
		p := pop3.New(pop3.Opt{
			Host:       c.Target,
			Port:       c.Port,
			TLSEnabled: c.Encrypted,
			Dialer: dialFunc(func(network, address string) (net.Conn, error) {
				conn, err := dialAttempt(ctx, network, address)
				socket = conn
				return conn, err
			}),
		})

		conn, err := p.NewConn()
		if err != nil {
			checkResult.Error = "connection to server failed"
			checkResult.Debug = err.Error()
			return checkResult
		}
		// Authenticate.
		if len(c.CredLists) > 0 {
			username, password, err := c.getCreds(teamID)
			if err != nil {
				checkResult.Error = "error getting creds"
				checkResult.Debug = err.Error()
				return checkResult
			}

			if c.Domain != "" {
				username = username + c.Domain
			}
			if err := conn.Auth(username, password); err != nil {
				checkResult.Error = "login failed"
				checkResult.Debug = "creds " + username + ":" + password + ", error: " + err.Error()
				return checkResult
			}

			_, _, err = conn.Stat()
			if err != nil {
				checkResult.Error = "listing mailboxes failed"
				checkResult.Debug = err.Error()
				return checkResult
			}
			checkResult.Status = true
			checkResult.Debug = "mailbox listed successfully with creds " + username + ":" + password
			return checkResult
		}

		checkResult.Status = true
		checkResult.Debug = "smtp server responded to request (anonymous)"
		return checkResult
	})
}

func (c *Pop3) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Pop3"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "pop3"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		c.Port = 110
	}

	return nil
}
