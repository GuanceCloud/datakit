// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"context"
	"errors"
	"fmt"
	"net"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

// DNS checks the concrete address under its query deadline, before any transport opens.
func (ipt *Input) dnsResolvedIPValidator() func(context.Context, net.IP) error {
	if ipt == nil || !ipt.DisableInternalNetworkTask {
		return nil
	}
	cidrs := append([]string(nil), ipt.DisabledInternalNetworkCIDRList...)
	return func(ctx context.Context, ip net.IP) error {
		if ip == nil {
			return errors.New("resolved IP is empty")
		}
		internal, err := httpapi.IsInternalHostContext(ctx, ip.String(), cidrs)
		if err != nil {
			return err
		}
		if internal {
			return fmt.Errorf("internal address %s is blocked", ip)
		}
		return nil
	}
}

func safeDNSTaskError(class string, err error, raw string) string {
	if class == dt.ClassDNS {
		return "invalid DNS task configuration"
	}
	return redactNetPathTaskError(err, raw)
}

type dnsMeasurement struct{}

func (*dnsMeasurement) Info() *inputs.MeasurementInfo {
	text := func(desc string) *inputs.FieldInfo {
		return &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: desc}
	}
	number := func(unit, desc string) *inputs.FieldInfo {
		return &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: unit, Desc: desc}
	}
	boolean := func(desc string) *inputs.FieldInfo {
		return &inputs.FieldInfo{DataType: inputs.Bool, Type: inputs.Gauge, Unit: inputs.NoUnit, Desc: desc}
	}
	return &inputs.MeasurementInfo{
		Name: "dns_dial_testing", Cat: point.DialTesting,
		Desc: "DNS synthetic test results.", DescZh: "DNS 拨测结果。",
		Tags: withCommonDialtestingTags(map[string]interface{}{
			"domain":       &inputs.TagInfo{Desc: "Queried DNS name."},
			"dns_server":   &inputs.TagInfo{Desc: "Configured DNS resolver host."},
			"dns_protocol": &inputs.TagInfo{Desc: "Configured DNS transport: auto, udp, tcp, dot, doh or doq."},
			"dest_host":    &inputs.TagInfo{Desc: "DNS resolver host."},
			"dest_port":    &inputs.TagInfo{Desc: "DNS resolver port."},
			"dest_ip":      &inputs.TagInfo{Desc: "Actual resolver IP used by the transport."},
			"proto":        &inputs.TagInfo{Desc: "Always dns."},
		}),
		Fields: withTaskIDField(map[string]interface{}{
			"seq_number":            number(inputs.NCount, "Execution sequence number."),
			"success":               number(inputs.NoUnit, "1 on success, -1 on failure."),
			"response_time":         number(inputs.DurationUS, "Total execution time, including bootstrap and handshakes."),
			"bootstrap_source":      text("server_ip, literal_ip or system_resolver."),
			"bootstrap_time":        number(inputs.DurationUS, "Resolver hostname lookup time."),
			"dns_query_time":        number(inputs.DurationUS, "Total DNS query time."),
			"handshake_time":        number(inputs.DurationUS, "Encrypted transport handshake time."),
			"query_count":           number(inputs.NCount, "Requested record type count."),
			"completed_query_count": number(inputs.NCount, "Queries with DNS responses."),
			"answer_count":          number(inputs.NCount, "Relevant answer record count before display truncation."),
			"dns_queries":           text("JSON string of per-type responses, flags, records, transport and timings."),
			"assertion_results":     text("JSON string of assertion results: passed, failed or skipped."),
			"details_truncated":     boolean("True when result details were limited for reporting."),
			"error_code":            text("Normalized execution or assertion error code."),
			"fail_reason":           text("Failure description."),
			"certificate_verified":  boolean("True when the transport verified the certificate."),
			"tls_version":           text("Negotiated TLS version."),
			"server_name":           text("TLS server name."),
			"ssl_cert_not_after":    number(inputs.TimestampUS, "Certificate expiration time."),
			"http_protocol":         text("Negotiated DoH HTTP version."),
			"http_status_code":      number(inputs.NoUnit, "DoH HTTP status code."),
			"task":                  text("Sanitized task JSON."),
			"config_vars":           text("Task variables with secure values removed."),
			"message":               text("JSON string containing execution status."),
		}),
	}
}
