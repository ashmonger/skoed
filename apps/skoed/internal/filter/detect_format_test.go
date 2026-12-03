package filter

import (
	"reflect"
	"strings"
	"testing"
)

// oisdSample is the start of https://big.oisd.nl: an "[Adblock Plus]"
// header, "!" comment lines, then "||domain^" rules.
const oisdSample = `[Adblock Plus]
! Version: 202612020101
! Title: oisd big
! Description: Block Ads, (Mobile) App Ads, Tracking, CryptoJacking, Homograph attacks, Malware, Phishing, Scam
! Syntax: AdBlock
! Entries: 3
! Last modified: 2026-12-02T01:01:01+0000
! Expires: 1 hours
! Homepage: https://oisd.nl

||a.example^
||b.example^
||c.example^
`

const hostsSample = `# Title: hosts sample
# Last modified: 2026-12-02

127.0.0.1 localhost
0.0.0.0 a.example
0.0.0.0 b.example
`

const domainListSample = `# plain list
a.example
b.example
`

// TestDetectFormat covers the auto format of FS-BlocklistAddFromUrl and
// FS-BlocklistParseAskoedFormat: the format is decided on the first rule,
// not on a header or comment line, and a UTF-8 byte order mark before the
// first line is ignored.
func TestDetectFormat(t *testing.T) {
	for _, tc := range []struct {
		name, content, want string
	}{
		{"adblock with [Adblock Plus] header", oisdSample, "askoed"},
		{"adblock header only before rules", "[Adblock Plus 2.0]\n||a.example^\n", "askoed"},
		{"hosts", hostsSample, "hosts"},
		{"domain list", domainListSample, "domainlist"},
		{"empty", "", "domainlist"},
		{"BOM and adblock header", "\ufeff" + oisdSample, "askoed"},
		{"BOM and hosts comment", "\ufeff" + hostsSample, "hosts"},
		{"BOM and domain list comment", "\ufeff" + domainListSample, "domainlist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectFormat(strings.Split(tc.content, "\n")); got != tc.want {
				t.Errorf("detectFormat = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDownloadAutoDetectLoadsOnlyRules checks that a list downloaded in auto
// format loads its rules and nothing from its header or comments.
func TestDownloadAutoDetectLoadsOnlyRules(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"adblock", oisdSample, []string{"a.example", "b.example", "c.example"}},
		{"hosts", hostsSample, []string{"a.example", "b.example"}},
		{"domain list", domainListSample, []string{"a.example", "b.example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := downloadAutoDetect(strings.NewReader(tc.content))
			if err != nil {
				t.Fatalf("downloadAutoDetect: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("downloadAutoDetect = %q, want %q", got, tc.want)
			}
		})
	}
}
