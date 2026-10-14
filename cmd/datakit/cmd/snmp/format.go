// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmp

import (
	"fmt"

	"github.com/gosnmp/gosnmp"
)

func formatPDU(pdu gosnmp.SnmpPDU) string {
	switch pdu.Type { //nolint:exhaustive // Other types use their GoSNMP type name and value.
	case gosnmp.OctetString:
		if b, ok := pdu.Value.([]byte); ok {
			for _, c := range b {
				if (c < 32 && c != '\n' && c != '\r' && c != '\t') || c > 126 {
					return fmt.Sprintf("%s = Hex-STRING: % X", pdu.Name, b)
				}
			}
			return fmt.Sprintf("%s = STRING: %s", pdu.Name, b)
		}
	case gosnmp.ObjectIdentifier:
		return fmt.Sprintf("%s = OID: %v", pdu.Name, pdu.Value)
	case gosnmp.Integer:
		return fmt.Sprintf("%s = INTEGER: %v", pdu.Name, pdu.Value)
	default:
	}
	return fmt.Sprintf("%s = %s: %v", pdu.Name, pdu.Type, pdu.Value)
}
