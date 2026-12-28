package checks

import (
	"context"
	"errors"
	"net"
)

type Tcp struct {
	Service
}

func (c Tcp) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", checkAddress(c.Target, c.Port))
		if err != nil {
			checkResult.Error = "connection error"
			checkResult.Debug = err.Error()
			return checkResult
		}
		_ = conn.Close()
		checkResult.Status = true
		checkResult.Debug = "responded to request"
		return checkResult
	})
}

func (c *Tcp) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Tcp"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "tcp"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		return errors.New("port is required")
	}

	return nil
}
