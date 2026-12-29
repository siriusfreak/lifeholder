-- Tax vocabulary expand (docs/adr/0006-tax-system-seam.md §3 step 1 and §6, ADR 0002 §3; roadmap T2). Expand only
-- (ADR 0011): no stored value is rewritten, every CHECK accepts at least what it accepted before, and the previous
-- release, which writes bare rule ids, German categories and only tax_items.kz, keeps working.
--
-- - Rule ids: tax_findings.rule_id and tax_items.origin accept the namespaced form ("de:R010", "rule:de:R013") beside
--   the bare one. This release reads both, matches both on write and still writes bare ids; the next release rewrites
--   the stored ids (T7), the one after drops the bare form (T10).
-- - Vocabularies: the category, form, tax-class, state and church lists of the tax core and the register sets
--   tax_purchase_lines.category and .depreciation and tax_insurances.ins_type become shapes. A value without a
--   namespace is a German one (the stored values stay as they are); a pack's own values are written "<pack>:<key>".
--   The tax system validates the values in Go (taxsys.System.Validate) before every write.
-- - tax_items.form_ref: the form reference of any tax system beside the German Kennzahl (kz, three digits). The German
--   code writes both, readers take COALESCE(form_ref, kz). tax_items_form_ref_follows_kz keeps a mirrored form_ref in
--   step when a writer that knows only kz (the previous release) changes the Kennzahl.
-- - tax_persons.attrs: a tax system's person attributes (NL: birth date class, ruling); the German columns stay.
-- +goose Up
ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_rule_id_check,
    ADD CONSTRAINT tax_findings_rule_id_check
    CHECK (rule_id ~ '^(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39})$');
ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check,
    ADD CONSTRAINT tax_findings_form_check CHECK (form ~ '^([a-z]{2}:)?[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$');

ALTER TABLE tax_items DROP CONSTRAINT tax_items_origin_check,
    ADD CONSTRAINT tax_items_origin_check
    CHECK (origin ~ '^(manual|rule:(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}))$');
ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check,
    ADD CONSTRAINT tax_items_category_check
    CHECK (length(category) <= 60 AND category ~ '^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)+$');
ALTER TABLE tax_items
    ADD COLUMN form_ref text CONSTRAINT tax_items_form_ref_check CHECK (form_ref ~ '^[A-Za-z0-9][A-Za-z0-9:._/-]{0,59}$');

ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_tax_class_check,
    ADD CONSTRAINT tax_persons_tax_class_check CHECK (tax_class ~ '^([a-z]{2}:)?[A-Za-z0-9_]{1,20}$');
ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_state_check,
    ADD CONSTRAINT tax_persons_state_check CHECK (state ~ '^([a-z]{2}:)?[A-Z0-9]{1,3}$');
ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_church_check,
    ADD CONSTRAINT tax_persons_church_check CHECK (church ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');
ALTER TABLE tax_persons
    ADD COLUMN attrs jsonb NOT NULL DEFAULT '{}' CONSTRAINT tax_persons_attrs_check CHECK (jsonb_typeof(attrs) = 'object');

ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_category_check,
    ADD CONSTRAINT tax_purchase_lines_category_check
    CHECK (length(category) <= 60 AND category ~ '^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)*$');
ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_depreciation_check,
    ADD CONSTRAINT tax_purchase_lines_depreciation_check CHECK (depreciation ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');

ALTER TABLE tax_insurances DROP CONSTRAINT tax_insurances_ins_type_check,
    ADD CONSTRAINT tax_insurances_ins_type_check CHECK (ins_type ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');

-- A German item mirrors its Kennzahl into form_ref. The previous release updates kz alone (the trips and insurance
-- syncs, a register's rewrite): when kz changes, the statement leaves form_ref as it was and form_ref mirrored the old
-- kz, form_ref follows. A row whose form_ref is its own (another system's, kz NULL) is never touched.
-- +goose StatementBegin
CREATE FUNCTION tax_items_form_ref_follows_kz() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.kz IS DISTINCT FROM OLD.kz AND NEW.form_ref IS NOT DISTINCT FROM OLD.form_ref
       AND OLD.form_ref IS NOT DISTINCT FROM OLD.kz THEN
        NEW.form_ref := NEW.kz;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_items_form_ref_follows_kz BEFORE UPDATE OF kz ON tax_items
    FOR EACH ROW EXECUTE FUNCTION tax_items_form_ref_follows_kz();

-- +goose Down
-- Restores the closed lists of before; fails when a namespaced id or a value outside them was stored, which is the
-- point (the release that wrote it must be rolled back first).
DROP TRIGGER tax_items_form_ref_follows_kz ON tax_items;
DROP FUNCTION tax_items_form_ref_follows_kz();

ALTER TABLE tax_insurances DROP CONSTRAINT tax_insurances_ins_type_check,
    ADD CONSTRAINT tax_insurances_ins_type_check CHECK (ins_type IN ('unknown', 'kv_pkv_basis', 'pv_ppv',
    'kv_gkv_voluntary', 'kv_zusatz', 'pflege_zusatz', 'reise_kv', 'bu', 'unfall', 'haftpflicht', 'tierhalter_hp',
    'haus_grund_hp', 'berufshaftpflicht', 'kfz', 'risiko_lv', 'kapital_lv_alt', 'rente_alt_kapitalwahl', 'rente_alt',
    'kapital_lv_neu', 'ruerup', 'riester', 'bav', 'rechtsschutz', 'hausrat', 'wohngebaeude', 'reise', 'geraete',
    'gkv_statutory'));

ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_depreciation_check,
    ADD CONSTRAINT tax_purchase_lines_depreciation_check CHECK (depreciation IN ('immediate', 'gwg', 'one_year', 'linear'));
ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_category_check,
    ADD CONSTRAINT tax_purchase_lines_category_check CHECK (category IN ('unclassified', 'none', 'wk.arbeitsmittel',
    'wk.fortbildung', 'wk.gewerkschaft', 'wk.other', 'sa.spende', '35a.haushaltsnah', '35a.handwerker', 'agb.krankheit',
    'insurance'));

ALTER TABLE tax_persons DROP COLUMN attrs;
ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_church_check,
    ADD CONSTRAINT tax_persons_church_check CHECK (church IN ('none', 'ev', 'rk', 'other'));
ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_state_check,
    ADD CONSTRAINT tax_persons_state_check CHECK (state IN ('BW', 'BY', 'BE', 'BB', 'HB', 'HH', 'HE', 'MV', 'NI', 'NW',
    'RP', 'SL', 'SN', 'ST', 'SH', 'TH'));
ALTER TABLE tax_persons DROP CONSTRAINT tax_persons_tax_class_check,
    ADD CONSTRAINT tax_persons_tax_class_check CHECK (tax_class IN ('I', 'II', 'III', 'IV', 'IV_F', 'V', 'VI'));

ALTER TABLE tax_items DROP COLUMN form_ref;
ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check,
    ADD CONSTRAINT tax_items_category_check CHECK (category = ANY ('{35a.handwerker,35a.haushaltsnah,35a.minijob,agb.krankheit,agb.pflege,ag.unterhalt,sa.spende,vors.bu,vors.gkv_basis_self,vors.kapital_lv_alt,vors.kv_refund,vors.kv_zusatz,vors.pflege_zusatz,vors.pkv_basis,vors.ppv_basis,vors.rente_alt,vors.ruerup,vors.versicherung,wk.arbeitsmittel,wk.fortbildung,wk.gewerkschaft,wk.other}'::text[]));
ALTER TABLE tax_items DROP CONSTRAINT tax_items_origin_check,
    ADD CONSTRAINT tax_items_origin_check CHECK (origin ~ '^(manual|rule:R[0-9]{3})$');

ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check,
    ADD CONSTRAINT tax_findings_form_check CHECK (form = ANY ('{AgB,AV,Haushaltsnahe,KAP,KAP-INV,main,N,Sonderausgaben,Unterhalt,Vorsorgeaufwand}'::text[]));
ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_rule_id_check,
    ADD CONSTRAINT tax_findings_rule_id_check CHECK (rule_id ~ '^R[0-9]{3}$');
