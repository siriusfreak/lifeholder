-- The OpenAI-compatible LLM backend had the legacy label "tokenfactory"; its id is "openai_compat" now (internal/platform/llm ProviderOpenAICompat). This rewrites the
-- label wherever a provider was recorded: on derived values (provenance only, no content) and in
-- the members' LLM logs. Readers map the old id too (llm.CanonicalProvider), so a row written by an
-- older binary after this ran still reads right. One-off and idempotent.
--
-- FORCE RLS is lifted per table for the statement, as in 20270131012000_tasks_drift_title_amounts.sql;
-- the touch triggers are disabled around it so updated_at keeps saying when a person or a job last
-- changed the record (documents show it, and it keys the references cache). documents' history
-- trigger records nothing without a member scope. transactions.category_model is left alone: finance
-- categorisation never routes to the secondary backend (llm.Policy AllowFallback false).
-- +goose Up
ALTER TABLE documents NO FORCE ROW LEVEL SECURITY;
ALTER TABLE documents DISABLE TRIGGER documents_touch;
UPDATE documents SET extraction_provider = 'openai_compat' WHERE extraction_provider = 'tokenfactory';
UPDATE documents SET pages_proposal = jsonb_set(pages_proposal, '{provider}', '"openai_compat"')
 WHERE pages_proposal ->> 'provider' = 'tokenfactory';
ALTER TABLE documents ENABLE TRIGGER documents_touch;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;

ALTER TABLE emails NO FORCE ROW LEVEL SECURITY;
ALTER TABLE emails DISABLE TRIGGER emails_touch;
UPDATE emails SET llm_provider = 'openai_compat' WHERE llm_provider = 'tokenfactory';
ALTER TABLE emails ENABLE TRIGGER emails_touch;
ALTER TABLE emails FORCE ROW LEVEL SECURITY;

ALTER TABLE mail_extractions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE mail_extractions DISABLE TRIGGER mail_extractions_touch;
UPDATE mail_extractions SET llm_provider = 'openai_compat' WHERE llm_provider = 'tokenfactory';
ALTER TABLE mail_extractions ENABLE TRIGGER mail_extractions_touch;
ALTER TABLE mail_extractions FORCE ROW LEVEL SECURITY;

ALTER TABLE chat_messages NO FORCE ROW LEVEL SECURITY;
ALTER TABLE chat_messages DISABLE TRIGGER chat_messages_touch;
UPDATE chat_messages SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE chat_messages ENABLE TRIGGER chat_messages_touch;
ALTER TABLE chat_messages FORCE ROW LEVEL SECURITY;

ALTER TABLE payslips NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payslips DISABLE TRIGGER payslips_touch;
UPDATE payslips SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE payslips ENABLE TRIGGER payslips_touch;
ALTER TABLE payslips FORCE ROW LEVEL SECURITY;

ALTER TABLE wage_certificates NO FORCE ROW LEVEL SECURITY;
ALTER TABLE wage_certificates DISABLE TRIGGER wage_certificates_touch;
UPDATE wage_certificates SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE wage_certificates ENABLE TRIGGER wage_certificates_touch;
ALTER TABLE wage_certificates FORCE ROW LEVEL SECURITY;

ALTER TABLE subscription_terms_suggestions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE subscription_terms_suggestions DISABLE TRIGGER subscription_terms_suggestions_touch;
UPDATE subscription_terms_suggestions SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE subscription_terms_suggestions ENABLE TRIGGER subscription_terms_suggestions_touch;
ALTER TABLE subscription_terms_suggestions FORCE ROW LEVEL SECURITY;

ALTER TABLE utility_letters NO FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_letters DISABLE TRIGGER utility_letters_touch;
UPDATE utility_letters SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE utility_letters ENABLE TRIGGER utility_letters_touch;
ALTER TABLE utility_letters FORCE ROW LEVEL SECURITY;

ALTER TABLE llm_calls NO FORCE ROW LEVEL SECURITY;
UPDATE llm_calls SET provider = 'openai_compat' WHERE provider = 'tokenfactory';
ALTER TABLE llm_calls FORCE ROW LEVEL SECURITY;

-- +goose Down
-- Data only: the readers accept both ids.
SELECT 1;
