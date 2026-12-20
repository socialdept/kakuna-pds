package server

import (
	"fmt"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/helpers"
)

// The preview's inbox. Every API call that makes a server send an email puts the message here instead, with the
// subject and text the server writes and a new code. A toast on the page shows each one as it arrives. The fixed sample codes
// keep working, so a scripted test can sign in without reading the inbox.

type kakunaPreviewMail struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	To        string `json:"to"`
	Handle    string `json:"handle"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Code      string `json:"code,omitempty"`
	SentAt    string `json:"sentAt"`
	ExpiresAt string `json:"expiresAt,omitempty"`

	did     string
	expires time.Time
	used    bool
}

// kakunaPreviewMailText is the subject and text the server sends for each kind of email.
func kakunaPreviewMailText(kind, email, handle, code string) (string, string) {
	host := kakunaPreviewHostname
	switch kind {
	case kakunaMailWelcome:
		return "Welcome to " + host, fmt.Sprintf("Welcome to %s! Your handle is %s.", email, handle)
	case kakunaMailPasswordReset:
		return "Password reset for " + host, fmt.Sprintf("Hello %s. Your password reset code is %s. This code will expire in ten minutes.", handle, code)
	case kakunaMailEmailUpdate:
		return "Email update for " + host, fmt.Sprintf("Hello %s. Your email update code is %s. This code will expire in ten minutes.", handle, code)
	case kakunaMailEmailVerification:
		return "Email verification for " + host, fmt.Sprintf("Hello %s. Your email verification code is %s. This code will expire in ten minutes.", handle, code)
	case kakunaMailAccountDelete:
		return "Account Deletion Request for " + host, fmt.Sprintf("Hello %s. Your account deletion code is %s. This code will expire in fifteen minutes. If you did not request this, please ignore this email.", handle, code)
	}
	return "2FA code for " + host, fmt.Sprintf("Hello %s. Your 2FA code is %s. This code will expire in ten minutes.", handle, code)
}

// send puts an email for the account in the inbox, with a new code unless it is a welcome. A new code of the same
// kind replaces the account's last one, as the server's single code column does.
func (v *kakunaPreviewVisitor) send(kind string, a *kakunaPreviewAccount) {
	now := time.Now()
	m := kakunaPreviewMail{ID: kakunaPreviewRandomID("mail-"), Type: kind, Handle: a.account.Handle, SentAt: kakunaISOTime(now), did: a.account.Did}
	if a.account.Email != nil {
		m.To = *a.account.Email
	}
	if kind != kakunaMailWelcome {
		m.Code = fmt.Sprintf("%s-%s", helpers.RandomVarchar(5), helpers.RandomVarchar(5))
		m.expires = now.Add(kakunaMailCodeLifetime(kind))
		m.ExpiresAt = kakunaISOTime(m.expires)
		for i := range v.mail {
			if v.mail[i].did == m.did && v.mail[i].Type == kind {
				v.mail[i].used = true
			}
		}
	}
	m.Subject, m.Body = kakunaPreviewMailText(kind, m.To, m.Handle, m.Code)
	v.mail = append(v.mail, m)
}

// useCode checks a code the page sends back for the account (did "" for any account, as a password reset does).
// The sample code is always accepted and the sample expired code always refused. A code from the inbox works once.
func (v *kakunaPreviewVisitor) useCode(did, kind, code string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	switch code {
	case kakunaPreviewEmailCode:
		return nil
	case kakunaPreviewExpiredCode:
		return errKakunaExpiredCode
	}
	for i := range v.mail {
		m := &v.mail[i]
		if m.Type != kind || m.Code != code || (did != "" && m.did != did) {
			continue
		}
		if m.used {
			return errKakunaInvalidCode
		}
		if time.Now().After(m.expires) {
			return errKakunaExpiredCode
		}
		m.used = true
		return nil
	}
	return errKakunaInvalidCode
}

// useToken is useCode for the endpoints whose refusal is the server's "Invalid token".
func (v *kakunaPreviewVisitor) useToken(did, kind, token string) error {
	if err := v.useCode(did, kind, token); err != nil {
		return errKakunaInvalidToken
	}
	return nil
}
