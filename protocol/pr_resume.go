package protocol

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var pullRequestURLPattern = regexp.MustCompile(`^https://github\.com/([a-zA-Z0-9](?:[a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?)/([a-zA-Z0-9._-]{1,100})/pull/([1-9][0-9]{0,19})(?:/changes)?$`)

// NormalizePullRequestURL accepts the canonical GitHub pull request URL and its Changes tab.
func NormalizePullRequestURL(value string) (string, error) {
	match := pullRequestURLPattern.FindStringSubmatch(value)
	if match == nil || match[2] == "." || match[2] == ".." {
		return "", errors.New("pull request URL must be https://github.com/OWNER/REPO/pull/N or its /changes tab")
	}
	if _, err := strconv.ParseUint(match[3], 10, 64); err != nil {
		return "", errors.New("pull request number is too large")
	}
	return "https://github.com/" + strings.ToLower(match[1]) + "/" + strings.ToLower(match[2]) + "/pull/" + match[3], nil
}
