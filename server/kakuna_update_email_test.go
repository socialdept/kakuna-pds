package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/models"
)

// The reference PDS answers TokenRequired, not InvalidToken, when the code is missing.
func TestUpdateEmailWithoutTokenIsTokenRequired(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "alice.pds.test")
	s.setEmailConfirmed(t, acct.Did, true)

	code, body := callUpdateEmail(t, s, acct, `{"email":"other@example.com"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, `"TokenRequired"`) {
		t.Fatalf("changing a confirmed address: expected 400 TokenRequired, got %d %s", code, body)
	}

	if err := s.db.Exec(context.Background(), "UPDATE repos SET two_factor_type = ? WHERE did = ?", nil, models.TwoFactorTypeEmail, acct.Did).Error; err != nil {
		t.Fatalf("set 2fa: %v", err)
	}
	code, body = callUpdateEmail(t, s, acct, fmt.Sprintf(`{"email":%q,"emailAuthFactor":false}`, acct.Email))
	if code != http.StatusBadRequest || !strings.Contains(body, `"TokenRequired"`) {
		t.Fatalf("turning off email 2FA: expected 400 TokenRequired, got %d %s", code, body)
	}
}
