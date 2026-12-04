package users

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

var supportedLanguages = []string{"en", "ko", "vi"}

type preferenceRecord struct {
	Language              string
	OnboardingCompletedAt *time.Time
}

type preferenceRepository interface {
	get(context.Context, string) (preferenceRecord, error)
	update(context.Context, string, *string, *time.Time) (preferenceRecord, error)
}

type preferenceStore struct{ db *pgxpool.Pool }

func (s *preferenceStore) get(ctx context.Context, subject string) (preferenceRecord, error) {
	var out preferenceRecord
	err := s.db.QueryRow(ctx, `SELECT language, onboarding_completed_at
		FROM fleet.user_preferences WHERE subject=$1`, subject).
		Scan(&out.Language, &out.OnboardingCompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return preferenceRecord{Language: "en"}, nil
	}
	return out, err
}

func (s *preferenceStore) update(ctx context.Context, subject string, language *string, completed *time.Time) (preferenceRecord, error) {
	var out preferenceRecord
	err := s.db.QueryRow(ctx, `INSERT INTO fleet.user_preferences(subject, language, onboarding_completed_at)
		VALUES ($1, COALESCE($2, 'en'), $3)
		ON CONFLICT (subject) DO UPDATE SET
			language = COALESCE($2, fleet.user_preferences.language),
			onboarding_completed_at = COALESCE($3, fleet.user_preferences.onboarding_completed_at),
			updated_at = now()
		RETURNING language, onboarding_completed_at`, subject, language, completed).
		Scan(&out.Language, &out.OnboardingCompletedAt)
	return out, err
}

func requireUser(ctx context.Context) (*auth.Principal, error) {
	p := auth.FromContext(ctx)
	if p == nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no principal"))
	}
	return p, nil
}

func preferencesAPI(record preferenceRecord) *apiv1.UserPreferences {
	out := &apiv1.UserPreferences{Language: record.Language}
	if record.OnboardingCompletedAt != nil {
		out.OnboardingCompletedAt = timestamppb.New(*record.OnboardingCompletedAt)
	}
	return out
}

func (h *handler) GetMyPreferences(ctx context.Context, _ *connect.Request[apiv1.GetMyPreferencesRequest]) (*connect.Response[apiv1.GetMyPreferencesResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	record, err := h.preferences.get(ctx, p.Subject)
	if err != nil {
		h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.preferences.read",
			Resource: "user/" + p.Subject, Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE})
		return nil, apierr.Internal(ctx, h.log, "get preferences", err)
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.preferences.read",
		Resource: "user/" + p.Subject, Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS})
	return connect.NewResponse(&apiv1.GetMyPreferencesResponse{Preferences: preferencesAPI(record)}), nil
}

func (h *handler) UpdateMyPreferences(ctx context.Context, req *connect.Request[apiv1.UpdateMyPreferencesRequest]) (*connect.Response[apiv1.UpdateMyPreferencesResponse], error) {
	p, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	var language *string
	if req.Msg.Language != nil {
		value := req.Msg.GetLanguage()
		if !slices.Contains(supportedLanguages, value) {
			return nil, apierr.InvalidArgument("language must be one of: en, ko, vi")
		}
		language = &value
	}
	var completed *time.Time
	if req.Msg.GetOnboardingCompletedAt() != nil {
		if err := req.Msg.GetOnboardingCompletedAt().CheckValid(); err != nil {
			return nil, apierr.InvalidArgument("invalid onboarding completion time")
		}
		value := req.Msg.GetOnboardingCompletedAt().AsTime()
		completed = &value
	}
	record, err := h.preferences.update(ctx, p.Subject, language, completed)
	if err != nil {
		h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.preferences.update",
			Resource: "user/" + p.Subject, Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE})
		return nil, apierr.Internal(ctx, h.log, "update preferences", err)
	}
	h.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "user.preferences.update",
		Resource: "user/" + p.Subject, Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS,
		Details: map[string]any{"language": record.Language, "onboarding_completed": record.OnboardingCompletedAt != nil}})
	return connect.NewResponse(&apiv1.UpdateMyPreferencesResponse{Preferences: preferencesAPI(record)}), nil
}
