// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package snmp implements local SNMP diagnostic commands.
package snmp

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/spf13/cobra"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmputil"
)

const defaultOID = "1.3.6.1"

type walkOptions struct {
	version, community, user, level, authProtocol, authKey, privProtocol, privKey, context, oid string
	port, timeout, retries                                                                      int
}

// NewSNMPCmd creates the SNMP diagnostic command.
func NewSNMPCmd() *cobra.Command {
	options := &walkOptions{}
	cmd := &cobra.Command{Use: "snmp", Short: "SNMP diagnostic tools"}
	walkCmd := &cobra.Command{
		Use:   "walk <IP>[:port] [OID]",
		Short: "Walk a device's OID tree and print its values",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWalk(cmd, options, args)
		},
	}
	f := walkCmd.Flags()
	f.StringVarP(&options.version, "snmp-version", "v", "", "SNMP version: 1, 2c, or 3 (default: 2c, or 3 if user is set)")
	f.StringVarP(&options.community, "community-string", "C", "", "SNMP v1/v2c community (default: public)")
	f.StringVarP(&options.user, "user-name", "u", "", "SNMP v3 security name")
	f.StringVarP(&options.level, "security-level", "l", "", "SNMP v3 security level: noAuthNoPriv, authNoPriv, authPriv")
	f.StringVarP(&options.authProtocol, "auth-protocol", "a", "", "SNMP v3 authentication protocol")
	f.StringVarP(&options.authKey, "auth-key", "A", "", "SNMP v3 authentication passphrase")
	f.StringVarP(&options.privProtocol, "priv-protocol", "x", "", "SNMP v3 privacy protocol")
	f.StringVarP(&options.privKey, "priv-key", "X", "", "SNMP v3 privacy passphrase")
	f.StringVarP(&options.context, "context", "N", "", "SNMP v3 context name")
	f.IntVar(&options.port, "port", 161, "SNMP UDP port")
	f.StringVar(&options.oid, "oid", "", "Root OID (alternative to positional OID)")
	f.IntVarP(&options.timeout, "timeout", "t", 10, "Request timeout in seconds")
	f.IntVarP(&options.retries, "retries", "r", 3, "Retries per request")
	cmd.AddCommand(walkCmd)
	return cmd
}

func runWalk(cmd *cobra.Command, options *walkOptions, args []string) error {
	if len(args) == 2 && options.oid != "" {
		return fmt.Errorf("specify OID either as an argument or with --oid")
	}
	oid := options.oid
	if len(args) == 2 {
		oid = args[1]
	}
	if oid == "" {
		oid = defaultOID
	}
	host, port, err := deviceAddress(args[0], options.port, cmd.Flags().Changed("port"))
	if err != nil {
		return err
	}
	session, err := newSession(options, host, port)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Connecting to %s:%d (timeout: %ds, retries: %d)\n", host, port, options.timeout, options.retries)
	if err := session.Connect(); err != nil {
		return fmt.Errorf("connect to %s:%d: %w", host, port, err)
	}
	defer func() { _ = session.Conn.Close() }()
	if err := session.Walk(oid, func(pdu gosnmp.SnmpPDU) error {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), formatPDU(pdu))
		return err
	}); err != nil {
		return fmt.Errorf("walk %s on %s:%d: %w", oid, host, port, err)
	}
	return nil
}

func deviceAddress(address string, flagPort int, portChanged bool) (string, uint16, error) {
	host, port := address, flagPort
	if splitHost, splitPort, err := net.SplitHostPort(address); err == nil {
		if portChanged {
			return "", 0, fmt.Errorf("specify port either in the address or with --port")
		}
		host = splitHost
		port, err = strconv.Atoi(splitPort)
		if err != nil {
			return "", 0, fmt.Errorf("invalid port %q: %w", splitPort, err)
		}
	}
	if net.ParseIP(strings.Trim(host, "[]")) == nil {
		return "", 0, fmt.Errorf("invalid device IP %q", host)
	}
	if port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("port must be between 1 and 65535")
	}
	return strings.Trim(host, "[]"), uint16(port), nil
}

func newSession(options *walkOptions, host string, port uint16) (*gosnmp.GoSNMP, error) {
	if options.timeout <= 0 || options.retries < 0 {
		return nil, fmt.Errorf("timeout must be positive and retries cannot be negative")
	}
	version := strings.ToLower(options.version)
	if version == "" {
		version = "2c"
		if options.user != "" {
			version = "3"
		}
	}
	session := &gosnmp.GoSNMP{
		Target:                  host,
		Port:                    port,
		Timeout:                 time.Duration(options.timeout) * time.Second,
		Retries:                 options.retries,
		UseUnconnectedUDPSocket: true,
	}
	switch version {
	case "1", "2", "2c":
		if options.user != "" || options.level != "" || options.authProtocol != "" || options.authKey != "" ||
			options.privProtocol != "" || options.privKey != "" || options.context != "" {
			return nil, fmt.Errorf("SNMP v3 options require --snmp-version 3")
		}
		session.Version = gosnmp.Version2c
		if version == "1" {
			session.Version = gosnmp.Version1
		}
		session.Community = options.community
		if session.Community == "" {
			session.Community = "public"
		}
	case "3":
		if options.user == "" {
			return nil, fmt.Errorf("--user-name is required for SNMP v3")
		}
		if options.community != "" {
			return nil, fmt.Errorf("--community-string cannot be used with SNMP v3")
		}
		auth, err := snmputil.GetAuthProtocol(options.authProtocol)
		if err != nil {
			return nil, err
		}
		priv, err := snmputil.GetPrivProtocol(options.privProtocol)
		if err != nil {
			return nil, err
		}
		if (auth == gosnmp.NoAuth) != (options.authKey == "") || (priv == gosnmp.NoPriv) != (options.privKey == "") {
			return nil, fmt.Errorf("SNMP v3 authentication/privacy protocol and passphrase must be provided together")
		}
		if priv != gosnmp.NoPriv && auth == gosnmp.NoAuth {
			return nil, fmt.Errorf("SNMP v3 privacy requires authentication")
		}
		level := gosnmp.NoAuthNoPriv
		expectedLevel := "noAuthNoPriv"
		if auth != gosnmp.NoAuth {
			level = gosnmp.AuthNoPriv
			expectedLevel = "authNoPriv"
		}
		if priv != gosnmp.NoPriv {
			level = gosnmp.AuthPriv
			expectedLevel = "authPriv"
		}
		if options.level != "" && !strings.EqualFold(options.level, expectedLevel) {
			return nil, fmt.Errorf("security level %q does not match the supplied credentials (expected %s)", options.level, expectedLevel)
		}
		session.Version = gosnmp.Version3
		session.SecurityModel = gosnmp.UserSecurityModel
		session.MsgFlags = level
		session.ContextName = options.context
		session.SecurityParameters = &gosnmp.UsmSecurityParameters{
			UserName: options.user, AuthenticationProtocol: auth, AuthenticationPassphrase: options.authKey,
			PrivacyProtocol: priv, PrivacyPassphrase: options.privKey,
		}
	default:
		return nil, fmt.Errorf("unsupported SNMP version %q (use 1, 2c, or 3)", options.version)
	}
	return session, nil
}
