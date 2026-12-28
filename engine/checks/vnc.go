package checks

import (
	"context"

	"github.com/mitchellh/go-vnc"
)

type Vnc struct {
	Service
}

func (c Vnc) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {

		// Configure the vnc client
		username, password, err := c.getCreds(teamID)
		if err != nil {
			checkResult.Error = "error getting creds"
			checkResult.Debug = err.Error()
			return checkResult
		}

		config := vnc.ClientConfig{
			Auth: []vnc.ClientAuth{
				&vnc.PasswordAuth{Password: password},
			},
		}

		// Dial the vnc server
		conn, err := dialAttempt(ctx, "tcp", checkAddress(c.Target, c.Port))
		if err != nil {
			checkResult.Error = "connection to vnc server failed"
			checkResult.Debug = err.Error() + " for creds " + username + ":" + password
			return checkResult
		}
		defer conn.Close()

		if _, err := vnc.Client(conn, &config); err != nil {
			checkResult.Error = "failed to log in to VNC server"
			checkResult.Debug = err.Error() + " for creds " + username + ":" + password
			return checkResult
		}

		checkResult.Status = true
		checkResult.Debug = "creds " + username + ":" + password
		return checkResult
	})
}

func (c *Vnc) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Vnc"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "vnc"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		c.Port = 5900
	}

	return nil
}
