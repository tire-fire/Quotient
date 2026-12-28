package checks

import (
	"context"
	"net"
	// why are there no good rdp libraries?
)

type Rdp struct {
	Service
}

func (c Rdp) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", checkAddress(c.Target, c.Port))
		if err != nil {
			checkResult.Error = "connection error"
			checkResult.Debug = err.Error()
			return checkResult
		}
		_ = conn.Close()
		checkResult.Status = true
		return checkResult
	})
}

func (c *Rdp) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Rdp"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "rdp"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		c.Port = 3389
	}

	return nil
}
