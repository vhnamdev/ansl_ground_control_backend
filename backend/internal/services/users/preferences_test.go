package users

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

type memoryPreferences struct {
	rows map[string]preferenceRecord
}

func (m *memoryPreferences) get(_ context.Context, subject string) (preferenceRecord, error) {
	if row, ok := m.rows[subject]; ok {
		return row, nil
	}
	return preferenceRecord{Language: "en"}, nil
}

func (m *memoryPreferences) update(_ context.Context, subject string, language *string, completed *time.Time) (preferenceRecord, error) {
	row := m.rows[subject]
	if row.Language == "" {
		row.Language = "en"
	}
	if language != nil {
		row.Language = *language
	}
	if completed != nil {
		row.OnboardingCompletedAt = completed
	}
	m.rows[subject] = row
	return row, nil
}

func TestPreferencesAreScopedToAuthenticatedSubject(t *testing.T) {
	store := &memoryPreferences{rows: map[string]preferenceRecord{}}
	audit := &recAudit{}
	h := &handler{preferences: store, audit: audit}
	userA := as(auth.RoleMember, "subject-a")
	userB := as(auth.RoleViewer, "subject-b")
	now := timestamppb.Now()

	updated, err := h.UpdateMyPreferences(userA, connect.NewRequest(&apiv1.UpdateMyPreferencesRequest{
		Language:              ptr("ko"),
		OnboardingCompletedAt: now,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Msg.GetPreferences().GetLanguage() != "ko" {
		t.Fatalf("A language = %q", updated.Msg.GetPreferences().GetLanguage())
	}
	b, err := h.GetMyPreferences(userB, connect.NewRequest(&apiv1.GetMyPreferencesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if b.Msg.GetPreferences().GetLanguage() != "en" || b.Msg.GetPreferences().GetOnboardingCompletedAt() != nil {
		t.Fatalf("B observed A preferences: %+v", b.Msg.GetPreferences())
	}
	a, err := h.GetMyPreferences(userA, connect.NewRequest(&apiv1.GetMyPreferencesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if a.Msg.GetPreferences().GetLanguage() != "ko" || a.Msg.GetPreferences().GetOnboardingCompletedAt() == nil {
		t.Fatalf("A preferences lost: %+v", a.Msg.GetPreferences())
	}
}

func TestPreferencesValidateLanguageAndAuthentication(t *testing.T) {
	h := &handler{preferences: &memoryPreferences{rows: map[string]preferenceRecord{}}, audit: &recAudit{}}
	if _, err := h.UpdateMyPreferences(as(auth.RoleMember, "a"), connect.NewRequest(&apiv1.UpdateMyPreferencesRequest{
		Language: ptr("fr"),
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unsupported language error = %v", err)
	}
	if _, err := h.UpdateMyPreferences(as(auth.RoleMember, "a"), connect.NewRequest(&apiv1.UpdateMyPreferencesRequest{
		Language: ptr("vi"),
	})); err != nil {
		t.Fatalf("vi must be accepted: %v", err)
	}
	if _, err := h.GetMyPreferences(context.Background(), connect.NewRequest(&apiv1.GetMyPreferencesRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous read error = %v", err)
	}
}

func ptr(value string) *string { return &value }
