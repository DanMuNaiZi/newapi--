package common

import "strings"

// ObserveSystemFingerprint retains the first non-empty fingerprint declared by
// an upstream response for the current channel attempt. The value is
// diagnostic only and never affects routing, pricing, or the client response.
func (info *RelayInfo) ObserveSystemFingerprint(fingerprint string) {
	if info == nil {
		return
	}
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" || info.SystemFingerprint != "" {
		return
	}
	info.SystemFingerprint = fingerprint
}
