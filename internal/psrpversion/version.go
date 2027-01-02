// Package psrpversion checks negotiated PSRP feature versions.
package psrpversion

import (
	"strconv"
	"strings"
)

// Supports23 reports whether the peer supports the features added in PSRP 2.3.
func Supports23(version string) bool {
	major, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	n, err := strconv.ParseUint(minor, 10, 31)
	return major == "2" && err == nil && n >= 3
}
