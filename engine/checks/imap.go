package checks

import (
	"context"
	"crypto/tls"
	"net"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

type Imap struct {
	Service
	Domain    string
	Encrypted bool
}

func (c Imap) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		addr := checkAddress(c.Target, c.Port)
		var conn net.Conn
		var err error
		if c.Encrypted {
			conn, err = dialTLSAttempt(ctx, addr, &tls.Config{ServerName: c.Target, InsecureSkipVerify: true}) // #nosec G402 -- competition services may use self-signed certs
		} else {
			conn, err = dialAttempt(ctx, "tcp", addr)
		}
		if err != nil {
			checkResult.Error = "connection to server failed"
			checkResult.Debug = err.Error()
			return checkResult
		}
		var cl *client.Client
		defer func() {
			_ = conn.Close()
			if cl != nil {
				<-cl.LoggedOut()
			}
		}()
		opened, err := client.New(conn)
		if err != nil {
			checkResult.Error = "connection to server failed"
			checkResult.Debug = err.Error()
			return checkResult
		}
		cl = opened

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

			// Login
			err = cl.Login(username, password)
			if err != nil {
				checkResult.Error = "login failed"
				checkResult.Debug = "creds " + username + ":" + password + ", error: " + err.Error()
				return checkResult
			}
			// List mailboxes
			mailboxes := make(chan *imap.MailboxInfo)
			drained := make(chan struct{})
			go func() {
				defer close(drained)
				for range mailboxes {
				}
			}()
			err = cl.List("", "*", mailboxes)
			<-drained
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

func (c *Imap) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Imap"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Port == 0 {
		c.Port = 143
	}
	if c.Display == "" {
		c.Display = "imap"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}

	return nil
}
