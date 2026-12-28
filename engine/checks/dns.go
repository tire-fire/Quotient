package checks

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"

	"github.com/miekg/dns"
)

type Dns struct {
	Service
	Record []DnsRecord
}

type DnsRecord struct {
	Kind   string
	Domain string
	Answer []string
}

func (c Dns) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		// Pick a record
		record := c.Record[rand.Intn(len(c.Record))] // #nosec G404 -- non-crypto selection of DNS record to test
		fqdn := dns.Fqdn(strings.ReplaceAll(dns.Fqdn(record.Domain), "_", teamIdentifier))

		// Setup for dns query
		var msg dns.Msg

		// switch of kind of record (A, MX, etc)
		// TODO: add more values
		switch record.Kind {
		case "A":
			msg.SetQuestion(fqdn, dns.TypeA)
		case "MX":
			msg.SetQuestion(fqdn, dns.TypeMX)
		}

		client := dns.Client{Timeout: time.Duration(c.Timeout-1) * time.Second}
		addr := checkAddress(c.Target, c.Port)
		exchange := func() (*dns.Msg, time.Duration, error) {
			conn, err := client.DialContext(ctx, addr)
			if err != nil {
				return nil, 0, err
			}
			defer conn.Close()
			stop := interruptOnCancel(ctx, func() { _ = conn.Close() })
			defer stop()
			return client.ExchangeWithConnContext(ctx, &msg, conn)
		}
		in, rtt, err := exchange()
		if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
			in, rtt, err = exchange()
		}
		if err != nil {
			checkResult.Error = "error sending query"
			checkResult.Debug = "record " + record.Domain + ":" + fmt.Sprint(record.Answer) + fmt.Sprintf("(took %s)", rtt) + ": " + err.Error()
			return checkResult
		}

		// Check if we got any records
		if len(in.Answer) < 1 {
			checkResult.Error = "no records received"
			checkResult.Debug = "record " + record.Domain + "-> " + fmt.Sprint(record.Answer)
			return checkResult
		}

		// Loop through results and check for correct match
		for _, answer := range in.Answer {
			// Check if an answer matches an expected value for its record type
			for _, expectedAnswer := range record.Answer {
				expectedAnswer = strings.ReplaceAll(expectedAnswer, "_", teamIdentifier)
				if dnsAnswerMatches(answer, expectedAnswer) {
					checkResult.Status = true
					checkResult.Debug = fmt.Sprintf("record %s returned %s. acceptable answers were: %v", record.Domain, expectedAnswer, record.Answer)
					return checkResult
				}
			}
		}

		// If we reach here no records matched expected IP and check fails
		checkResult.Error = "incorrect answer(s) received from DNS"
		checkResult.Debug = "record " + record.Domain + "-> acceptable answers were: " + fmt.Sprint(record.Answer) + ", received " + fmt.Sprint(in.Answer)
		return checkResult
	})
}

// dnsAnswerMatches compares an A answer's address, or an MX answer's mail
// exchanger (case-insensitively, as a fully qualified name), to expected.
func dnsAnswerMatches(answer dns.RR, expected string) bool {
	switch rr := answer.(type) {
	case *dns.A:
		return rr.A.String() == expected
	case *dns.MX:
		return strings.EqualFold(rr.Mx, dns.Fqdn(expected))
	}
	return false
}

func (c *Dns) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Dns"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Port == 0 {
		c.Port = 53
	}
	if len(c.Record) < 1 {
		return errors.New("dns check " + c.Name + " has no records")
	}
	if c.Display == "" {
		c.Display = "dns"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	for _, record := range c.Record {
		if record.Kind != "A" && record.Kind != "MX" {
			return fmt.Errorf("dns check %s: unsupported record kind %q (supported: A, MX)", c.Name, record.Kind)
		}
	}

	return nil
}
