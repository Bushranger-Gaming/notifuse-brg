package addresscheck

import "strings"

// roleLocalParts are the local parts that name a function, not a person (RFC 2142 and the
// usual company mailboxes). A role address is risky, never rejected: it is often a real
// shared mailbox, but its owner rarely chose to join a list.
var roleLocalParts = map[string]struct{}{
	"abuse": {}, "accounts": {}, "admin": {}, "administrator": {}, "billing": {}, "contact": {},
	"customerservice": {}, "devnull": {}, "do-not-reply": {}, "donotreply": {}, "enquiries": {},
	"enquiry": {}, "feedback": {}, "help": {}, "helpdesk": {}, "hostmaster": {}, "info": {},
	"jobs": {}, "legal": {}, "mailer-daemon": {}, "marketing": {}, "news": {}, "newsletter": {},
	"no-reply": {}, "noreply": {}, "office": {}, "orders": {}, "postmaster": {}, "press": {},
	"privacy": {}, "root": {}, "sales": {}, "security": {}, "service": {}, "support": {},
	"webmaster": {}, "www": {},
}

// isRoleLocal reports whether the local part is a role name. A '+tag' suffix does not hide it:
// info+promo@ is still info@.
func isRoleLocal(local string) bool {
	local = strings.ToLower(local)
	if plus := strings.IndexByte(local, '+'); plus > 0 {
		local = local[:plus]
	}
	_, ok := roleLocalParts[local]
	return ok
}
