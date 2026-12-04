CREATE TABLE user_preferences (
  subject                 text PRIMARY KEY,
  language                text NOT NULL DEFAULT 'en'
                          CHECK (language IN ('en', 'ko')),
  onboarding_completed_at timestamptz,
  updated_at              timestamptz NOT NULL DEFAULT now()
);
