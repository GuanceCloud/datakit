// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package sensitive

import (
	"net/url"
	"regexp"
	"strings"
)

// Token fields may have bare or quoted keys in collector TOML and log output.
const tokenField = `(?i)(?:\btoken|"token"|'token')\s*[:=]\s*`

const encodedQueryKey = `[?&][[:alnum:]]*%[[:alnum:]%]*=`

var (
	// A token field in arbitrary collector configuration or log text may be a third-party credential.
	bareTokenRegexp         = regexp.MustCompile(`(?i)([?&]token=)[^&#\s"'<>\\]+|(` + tokenField + `)[^&\s"',\]<>]+`)
	quotedTokenRegexp       = regexp.MustCompile("(" + tokenField + `")(?:\\.|[^"\\\r\n])*"`)
	literalTokenRegexp      = regexp.MustCompile("(" + tokenField + `')[^'\r\n]*'`)
	encodedQueryParam       = regexp.MustCompile(encodedQueryKey + `[^&\s"'<>]+`)
	configEncodedQueryParam = regexp.MustCompile(encodedQueryKey + `[^&#\s"'<>\\]+`)
	passwordKVRegexp        = regexp.MustCompile(`(pass|password|bearer_token_string|sk|token)\s*=\s*"(?:\\.|[^"\\\r\n])*"`)
	passwordArgRegexp       = regexp.MustCompile(`('--password'\s*,\s*)'.*'\s*,`)
	userInfoURIRegexp       = regexp.MustCompile(`(["']?[A-Za-z0-9]+)\:\/\/([A-Za-z0-9_]+)\:(.+)\@`)
	pathTokenRegexp         = regexp.MustCompile(`(?i)(/v1/check/token/)[^/?#\s"'<>\\]+`)
	logSecretRegexp         = regexp.MustCompile(`(?i)([?&](?:token|key|kv|secret|password|passwd|auth|credential)=)[^&\s]+|([A-Za-z0-9_]*(?:token|key|kv|secret|password|passwd|auth|credential)[A-Za-z0-9_]*\s*[:=]\s*["']?)[^"',\s\]]+`)
	sensitiveKeyPattern     = regexp.MustCompile(`(?i)(password|token|key_pw|secret|key)`)
)

func RedactBugReportString(str string, kinds []string) string {
	return redactString(str, kinds, configEncodedQueryParam)
}

func redactString(str string, kinds []string, encodedParam *regexp.Regexp) string {
	for _, kind := range kinds {
		switch kind {
		case "dataway":
			if strings.Contains(str, "%") {
				str = encodedParam.ReplaceAllStringFunc(str, func(param string) string {
					key, _, _ := strings.Cut(param, "=")
					name, err := url.QueryUnescape(key[1:]) // skip '?' or '&'
					if err == nil && strings.EqualFold(name, "token") {
						return key + "=******"
					}
					return param
				})
			}
			str = bareTokenRegexp.ReplaceAllString(str, `${1}${2}******`)
			str = quotedTokenRegexp.ReplaceAllString(str, `${1}******"`)
			str = literalTokenRegexp.ReplaceAllString(str, `${1}******'`)
		case "password":
			str = passwordKVRegexp.ReplaceAllString(str, `${1} = "******"`)
			str = passwordArgRegexp.ReplaceAllString(str, `${1}'******',`)
		case "uri":
			str = userInfoURIRegexp.ReplaceAllString(str, `${1}://${2}:******@`)
		default:
		}
	}

	return str
}

func IsSensitiveKey(key string) bool {
	return sensitiveKeyPattern.MatchString(key)
}

func RedactLogString(str string) string {
	str = redactString(str, []string{"dataway", "password", "uri"}, encodedQueryParam)
	str = logSecretRegexp.ReplaceAllString(str, `${1}${2}******`)
	return RedactTokenPath(str)
}

// RedactTokenPath masks the candidate credential sent to the token-check API.
func RedactTokenPath(str string) string {
	return pathTokenRegexp.ReplaceAllString(str, `${1}******`)
}
