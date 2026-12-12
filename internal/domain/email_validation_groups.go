package domain

import "regexp"

// The provider groups of the verified pipeline: how an address's mail provider is told apart,
// because what a probe answer means depends on the provider (a safe answer proves the mailbox at
// Gmail and iCloud but not at a server that accepts everything; Microsoft's consumer mailboxes
// are asked differently; Yahoo is not asked at all yet).
//
// ONE definition, ported from Build B's temporary day-1 job (brg-crm, scripts/server/
// crm_smtp_probe.py at PR #81 head b57f1ba): the name regexes are its PROVIDER_GROUPS (lines
// 89-92) and the MX host patterns its MX_GROUPS (line 96), with the round-3 rulings' additions:
// the "icloud" group is called apple here, and a consumer Microsoft NAME whose MX host is under
// mx.microsoft is the microsoft group too (12 Dec ruling: hotmail and its like have moved to
// *.mx.microsoft; company domains on mail.protection.outlook.com are everyone else).
const (
	// EmailValidationGroupGmail: Gmail's own domain names.
	EmailValidationGroupGmail = "gmail"
	// EmailValidationGroupApple: iCloud (Build B's icloud group).
	EmailValidationGroupApple = "apple"
	// EmailValidationGroupMicrosoft: consumer Microsoft (Hotmail, Outlook.com, live, msn, and
	// any domain whose MX is Microsoft's consumer hosts).
	EmailValidationGroupMicrosoft = "microsoft"
	// EmailValidationGroupYahoo: Yahoo and the domains it hosts (btinternet.com, sky.com).
	EmailValidationGroupYahoo = "yahoo"
	// EmailValidationGroupOther: everyone else, Microsoft 365 company domains included.
	EmailValidationGroupOther = "other"
)

// emailValidationTLDString matches the tail of a provider's domain names (.com, .fr, .com.au,
// .co.uk - not outlook.somebody.com); Build B's _TLD, crm_smtp_probe.py line 88.
const emailValidationTLDString = `\.[a-z]{2,3}(\.[a-z]{2})?`

// emailValidationNameGroups are the provider names, by the address's domain alone (no lookup):
// Build B's PROVIDER_GROUPS, crm_smtp_probe.py lines 89-92.
var emailValidationNameGroups = []struct {
	group  string
	prefix *regexp.Regexp
}{
	{EmailValidationGroupGmail, regexp.MustCompile(`^(gmail|googlemail)\.com$`)},
	{EmailValidationGroupApple, regexp.MustCompile(`^(icloud|me|mac)\.com$`)},
	{EmailValidationGroupMicrosoft, regexp.MustCompile(`^(hotmail|outlook|live|msn|windowslive|passport)` + emailValidationTLDString + `$`)},
	{EmailValidationGroupYahoo, regexp.MustCompile(`^(yahoo|yahoo7|ymail|rocketmail|aol|aim)` + emailValidationTLDString + `$`)},
}

// emailValidationConsumerMicrosoft is the consumer Microsoft name prefix (for the MX rule).
var emailValidationConsumerMicrosoft = regexp.MustCompile(`^(hotmail|outlook|live|msn|windowslive|passport)`)

// emailValidationMXGroups maps an MX host suffix to its group: Build B's MX_GROUPS
// (crm_smtp_probe.py line 96: yahoodns.net is Yahoo, olc.protection.outlook.com is consumer
// Microsoft) plus mx.microsoft for a consumer Microsoft name (12 Dec ruling). A host matches on
// whole labels: "host.yahoodns.net" is Yahoo, "yahoodns.net.evil.example" is not.
var emailValidationMXGroups = []struct {
	group  string
	suffix string
}{
	{EmailValidationGroupYahoo, "yahoodns.net"},
	{EmailValidationGroupMicrosoft, "olc.protection.outlook.com"},
	{EmailValidationGroupMicrosoft, "mx.microsoft"},
}

// EmailValidationGroupsInOrder is every group, the order the settings and the report use.
var EmailValidationGroupsInOrder = []string{
	EmailValidationGroupGmail, EmailValidationGroupApple, EmailValidationGroupMicrosoft, EmailValidationGroupYahoo, EmailValidationGroupOther,
}

// hostUnder reports whether host is the suffix itself or ends on a whole label before it.
func hostUnder(host, suffix string) bool {
	return host == suffix || len(host) > len(suffix) && host[len(host)-len(suffix)-1] == '.' && host[len(host)-len(suffix):] == suffix
}

// EmailValidationGroupOf is the provider group of an address: its domain name first (no lookup),
// and for any other name its MX hosts, the answer the rules stage's DNS lookup already gave (no
// second lookup). Empty MX hosts mean the lookup did not answer: the group is decided by the
// name alone, as Build B decides a domain whose MX it could not read.
func EmailValidationGroupOf(email string, mxHosts []string) string {
	domain := ""
	if at := lastAt(email); at >= 0 {
		domain = lowerASCII(email[at+1:])
	}
	if group := emailValidationNameGroupOf(domain); group != "" {
		return group
	}
	for _, host := range mxHosts {
		for _, mx := range emailValidationMXGroups {
			if !hostUnder(lowerASCII(host), mx.suffix) {
				continue
			}
			if mx.group == EmailValidationGroupMicrosoft && mx.suffix == "mx.microsoft" &&
				!emailValidationConsumerMicrosoft.MatchString(domain) {
				// A company domain on *.mx.microsoft is everyone else; only a consumer
				// Microsoft name there is the microsoft group.
				continue
			}
			return mx.group
		}
	}
	return EmailValidationGroupOther
}

func emailValidationNameGroupOf(domain string) string {
	for _, name := range emailValidationNameGroups {
		if name.prefix.MatchString(domain) {
			return name.group
		}
	}
	return ""
}

func lastAt(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '@' {
			return i
		}
	}
	return -1
}

func lowerASCII(s string) string {
	out := []byte(s)
	upper := false
	for _, c := range out {
		if c >= 'A' && c <= 'Z' {
			upper = true
			break
		}
	}
	if !upper {
		return s
	}
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + ('a' - 'A')
		}
	}
	return string(out)
}
