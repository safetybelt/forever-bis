package adapter

import (
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
)

var issuesProperty = regexp.MustCompile(`(?m)^\s*knownIssues\s*:\s*\[`)
var issueLiteral = regexp.MustCompile(`(?s)^(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)")`)
var issueWhitespace = regexp.MustCompile(`(?s)^(?:\s+|//[^\n]*|/\*.*?\*/)*`)

// KnownIssues reads the pinned spec config's static warning strings.
func (p Presets) KnownIssues(name string) ([]string, error) {
	data, err := fs.ReadFile(p, name)
	if err != nil {
		return nil, err
	}
	source := string(data)
	start := issuesProperty.FindStringIndex(source)
	if start == nil {
		return nil, nil
	}
	var issues []string
	for rest := source[start[1]:]; ; {
		rest = rest[len(issueWhitespace.FindString(rest)):]
		if strings.HasPrefix(rest, "]") {
			return issues, nil
		}
		match := issueLiteral.FindStringSubmatch(rest)
		if match == nil {
			return nil, fmt.Errorf("%s: expected a string literal in knownIssues", name)
		}
		quote, literal := match[0][0], match[1]
		if quote == '"' {
			literal = match[2]
		}
		var issue strings.Builder
		for literal != "" {
			r, _, tail, err := strconv.UnquoteChar(literal, quote)
			if err != nil {
				return nil, fmt.Errorf("%s: knownIssues: %w", name, err)
			}
			issue.WriteRune(r)
			literal = tail
		}
		issues = append(issues, issue.String())
		rest = rest[len(match[0]):]
		rest = rest[len(issueWhitespace.FindString(rest)):]
		if strings.HasPrefix(rest, "]") {
			return issues, nil
		}
		if !strings.HasPrefix(rest, ",") {
			return nil, fmt.Errorf("%s: expected a comma or closing bracket in knownIssues", name)
		}
		rest = rest[1:]
	}
}
