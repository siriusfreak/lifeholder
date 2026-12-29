-- A token that may read mail is mail-tainted for good (AGENT-FIRST §1.6, ag-agent-mcp-mail-taint and
-- the owner's follow-up arch-mail-mcp): an MCP client keeps what it read in its context for as long as
-- it likes, so turning allow_mail off later does not make its plans clean again. mail_tainted_at is set
-- the first time allow_mail is on (also for the OAuth connector that has it today) and never cleared;
-- every agent session of the token starts mail-tainted, so its writes into what the spouse sees wait
-- for the owner's approval in the app.
-- +goose Up
ALTER TABLE mcp_tokens ADD COLUMN mail_tainted_at timestamptz;

-- +goose StatementBegin
CREATE FUNCTION lh_mcp_token_mail_taint() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.mail_tainted_at IS NOT NULL THEN
        NEW.mail_tainted_at := OLD.mail_tainted_at;
    ELSIF NEW.allow_mail THEN
        NEW.mail_tainted_at := COALESCE(NEW.mail_tainted_at, now());
    ELSE
        NEW.mail_tainted_at := NULL;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER mcp_tokens_mail_taint BEFORE INSERT OR UPDATE ON mcp_tokens FOR EACH ROW EXECUTE FUNCTION lh_mcp_token_mail_taint();

-- Today's mail tokens: the update must see every member's rows (lifeholder_owner does not bypass
-- the forced RLS).
ALTER TABLE mcp_tokens NO FORCE ROW LEVEL SECURITY;
UPDATE mcp_tokens SET mail_tainted_at = COALESCE(last_used_at, created_at) WHERE allow_mail;
ALTER TABLE mcp_tokens FORCE ROW LEVEL SECURITY;

-- +goose Down
DROP TRIGGER mcp_tokens_mail_taint ON mcp_tokens;
DROP FUNCTION lh_mcp_token_mail_taint();
ALTER TABLE mcp_tokens DROP COLUMN mail_tainted_at;
