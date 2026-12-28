package common

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"

	"github.com/samber/lo"
)

var (
	channelErrorRequestIDPattern    = regexp.MustCompile(`(?i)\b(request[_ -]?id)\s*[:=]\s*[a-z0-9._:-]+`)
	upstreamResponseBodyPattern     = regexp.MustCompile(`(?is)["']?\b(?:(?:request|response|raw)[_ -]?)?body\b["']?\s*[:=]\s*.*$`)
	upstreamTrailingMetadataPattern = regexp.MustCompile(`(?s)\s+\((?:\{.*\}|\[.*\])\)\s*$`)
	upstreamBearerPattern           = regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]+`)
	upstreamCredentialPattern       = regexp.MustCompile(`(?i)((?:["']?)\b(?:api[_ -]?key|access[_ -]?token|refresh[_ -]?token|session[_ -]?token|(?:proxy[_ -]?)?authorization|client[_ -]?secret|private[_ -]?key|password|secret|token)\b(?:["']?)\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;\}\]]+)`)
)

const LocalLogContentLimit = 2048

// LocalLogPreview limits log-only content unless debug logging is enabled.
func LocalLogPreview(content string) string {
	if DebugEnabled || len(content) <= LocalLogContentLimit {
		return content
	}
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", content[:LocalLogContentLimit], len(content), LocalLogContentLimit)
}

func GetStringIfEmpty(str string, defaultValue string) string {
	if str == "" {
		return defaultValue
	}
	return str
}

func GetRandomString(length int) string {
	if length <= 0 {
		return ""
	}
	return lo.RandomString(length, lo.AlphanumericCharset)
}

func MapToJsonStr(m map[string]any) string {
	bytes, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(bytes)
}

func StrToMap(str string) (map[string]any, error) {
	m := make(map[string]any)
	err := Unmarshal([]byte(str), &m)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func StrToJsonArray(str string) ([]any, error) {
	var js []any
	err := json.Unmarshal([]byte(str), &js)
	if err != nil {
		return nil, err
	}
	return js, nil
}

func IsJsonArray(str string) bool {
	var js []any
	return json.Unmarshal([]byte(str), &js) == nil
}

func IsJsonObject(str string) bool {
	var js map[string]any
	return json.Unmarshal([]byte(str), &js) == nil
}

func String2Int(str string) int {
	num, err := strconv.Atoi(str)
	if err != nil {
		return 0
	}
	return num
}

func StringsContains(strs []string, str string) bool {
	return slices.Contains(strs, str)
}

// StringToByteSlice []byte only read, panic on append
func StringToByteSlice(s string) []byte {
	tmp1 := (*[2]uintptr)(unsafe.Pointer(&s))
	tmp2 := [3]uintptr{tmp1[0], tmp1[1], tmp1[1]}
	return *(*[]byte)(unsafe.Pointer(&tmp2))
}

func EncodeBase64(str string) string {
	return base64.StdEncoding.EncodeToString([]byte(str))
}

func GetJsonString(data any) string {
	if data == nil {
		return ""
	}
	b, _ := json.Marshal(data)
	return string(b)
}

// NormalizeBillingPreference clamps the billing preference to valid values.
func NormalizeBillingPreference(pref string) string {
	switch strings.TrimSpace(pref) {
	case "subscription_first", "wallet_first", "subscription_only", "wallet_only":
		return strings.TrimSpace(pref)
	default:
		return "subscription_first"
	}
}

// MaskEmail masks a user email to prevent PII leakage in logs
// Returns "***masked***" if email is empty, otherwise shows only the domain part
func MaskEmail(email string) string {
	if email == "" {
		return "***masked***"
	}

	// Find the @ symbol
	_, after, ok := strings.Cut(email, "@")
	if !ok {
		// No @ symbol found, return masked
		return "***masked***"
	}

	// Return only the domain part with @ symbol
	return "***@" + after
}

// MaskSensitiveInfo moved to the conversion kit (kitutil) because the types
// package error formatting depends on it; host callers keep this name.
func MaskSensitiveInfo(str string, upstreamURLs ...string) string {
	return kitutil.MaskSensitiveInfo(str, upstreamURLs...)
}

// SanitizeUpstreamErrorMessage is shared by new diagnostics and old log rows.
// Its result still requires upstream error viewing permission.
func SanitizeUpstreamErrorMessage(message string, secrets ...string) string {
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if len(secret) >= 4 {
			message = strings.ReplaceAll(message, secret, "***")
		}
	}
	message = upstreamTrailingMetadataPattern.ReplaceAllString(message, " [metadata omitted]")
	message = upstreamResponseBodyPattern.ReplaceAllString(message, "body: [omitted]")
	message = upstreamBearerPattern.ReplaceAllString(message, "Bearer ***")
	message = upstreamCredentialPattern.ReplaceAllString(message, `${1}***`)
	return strings.TrimSpace(MaskSensitiveInfo(message))
}

func NormalizeChannelErrorMessage(message string) string {
	message = channelErrorRequestIDPattern.ReplaceAllString(message, `${1}=<id>`)
	return strings.Join(strings.Fields(message), " ")
}
