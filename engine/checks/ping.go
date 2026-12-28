package checks

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/go-ping/ping"
)

type Ping struct {
	Service
	Count           int
	AllowPacketLoss bool
	Percent         int
}

func (c Ping) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		// Create pinger
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, c.Target)
		if err != nil {
			checkResult.Error = "ping creation failed"
			checkResult.Debug = err.Error()
			return checkResult
		}

		addr := &addrs[0]
		for i := range addrs {
			if addrs[i].IP.To4() != nil {
				addr = &addrs[i]
				break
			}
		}
		pinger := ping.New(c.Target)
		pinger.SetIPAddr(addr)
		stop := interruptOnCancel(ctx, pinger.Stop)
		defer stop()

		// Send ping
		pinger.Count = c.Count
		pinger.Timeout = 5 * time.Second
		pinger.SetPrivileged(true)
		err = pinger.Run()
		if err != nil {
			checkResult.Error = "ping failed"
			checkResult.Debug = err.Error()
			return checkResult
		}

		stats := pinger.Statistics()
		// Check packet loss instead of count
		if c.AllowPacketLoss {
			if stats.PacketLoss >= float64(c.Percent) {
				checkResult.Error = "not enough pings succeeded"
				checkResult.Debug = "ping failed: packet loss of " + fmt.Sprintf("%.0f", stats.PacketLoss) + "% higher than limit of " + fmt.Sprintf("%d", c.Percent) + "%"
				return checkResult
			}
			// Check for failure
		} else if stats.PacketsRecv != c.Count {
			checkResult.Error = "not all pings succeeded"
			checkResult.Debug = "packet loss of " + fmt.Sprintf("%f", stats.PacketLoss)
			return checkResult
		}

		checkResult.Status = true
		return checkResult
	})
}

func (c *Ping) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Ping"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "ping"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Count == 0 {
		c.Count = 1
	}

	return nil
}
