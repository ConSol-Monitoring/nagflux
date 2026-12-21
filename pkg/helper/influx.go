package helper

import (
	"strings"

	"github.com/ConSol-Monitoring/nagflux/pkg/config"
)

// SanitizeInfluxInput adds backslashes to special chars.
func SanitizeInfluxInput(input string) string {
	if len(input) == 0 {
		return input
	}
	input = strings.ReplaceAll(input, "\r", `\r`)
	input = strings.ReplaceAll(input, "\n", `\n`)
	if string(input[0]) == `"` && string(input[len(input)-1]) == `"` {
		return input
	}
	if config.GetConfig().InfluxDBGlobal.NastyString != "" {
		input = strings.ReplaceAll(
			input,
			config.GetConfig().InfluxDBGlobal.NastyString,
			config.GetConfig().InfluxDBGlobal.NastyStringToReplace,
		)
	}
	input = strings.Trim(input, `'`)
	// A backslash only escapes the following space, comma or =, so it must
	// not be escaped itself: values ending in a backslash are unrepresentable
	// in line protocol, use InfluxDBGlobal.NastyString for those.
	input = strings.ReplaceAll(input, " ", `\ `)
	input = strings.ReplaceAll(input, ",", `\,`)
	input = strings.ReplaceAll(input, "=", `\=`)

	return input
}

var influxStringFieldEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// EscapeInfluxStringField escapes backslashes and double quotes, the characters
// line protocol requires to be escaped inside a double-quoted string field value.
func EscapeInfluxStringField(input string) string {
	return influxStringFieldEscaper.Replace(input)
}

// SanitizeMap calls SanitizeInfluxInput in key and value
func SanitizeMap(input map[string]string) map[string]string {
	result := map[string]string{}
	for k, v := range input {
		result[SanitizeInfluxInput(k)] = SanitizeInfluxInput(v)
	}
	return result
}
