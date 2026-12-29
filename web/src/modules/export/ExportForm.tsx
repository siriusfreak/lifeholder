import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  CheckCtl,
  type ObligationForm,
  SelectCtl,
  useObligationForm,
} from '../../components/obligations/form.tsx'
import {
  CreateExportRunRequestSchema,
  type GetExportOverviewResponse,
} from '../../gen/lifeholder/export/v1/export_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey, Messages } from '../../i18n/messages.ts'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import s from './export.module.css'
import { messages } from './i18n.ts'
import { ExportService, Lang, Preset, presetName, useInvalidateExport } from './queries.ts'

type T = TFunction<MessageKey<typeof messages>>

interface Values {
  preset: Preset
  taxYear: number
  lang: Lang
  includeHousehold: boolean
  includeFiles: boolean
  includeMail: boolean
  confirmMail: boolean
}

function defaultLang(locale: string): Lang {
  return locale === 'en' ? Lang.EN : locale === 'ru' ? Lang.RU : Lang.DE
}

function toRequest(v: Values): MessageInitShape<typeof CreateExportRunRequestSchema> {
  const tax = v.preset === Preset.TAX_ADVISOR
  return {
    preset: v.preset,
    lang: v.lang,
    includeHousehold: v.includeHousehold,
    includeFiles: v.includeFiles,
    includeMail: v.includeMail,
    confirmMail: v.includeMail && v.confirmMail,
    ...(tax ? { taxYear: v.taxYear } : {}),
  }
}

// «Новый экспорт»: what to export (everything, or one tax year for the Steuerberater), the table
// language, the household's shared data, the document files and, only with an explicit
// confirmation, the caller's own mail. The request's rules and the server's field errors land on
// the fields; a refusal that is no field's (one archive at a time) is said under the form.
export function ExportForm({
  open,
  overview,
  errors: moduleErrors,
  onClose,
}: {
  open: boolean
  overview: GetExportOverviewResponse
  errors: Messages
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const create = useMutation(ExportService.method.createExportRun)
  const invalidate = useInvalidateExport()
  const years = overview.taxYears
  const f = useObligationForm({
    open,
    initial: (): Values => ({
      preset: Preset.FULL,
      taxYear: years[0] ?? 0,
      lang: defaultLang(locale),
      includeHousehold: true,
      includeFiles: true,
      includeMail: false,
      confirmMail: false,
    }),
    schema: CreateExportRunRequestSchema,
    toRequest,
    check: (v) => ({
      taxYear: v.preset === Preset.TAX_ADVISOR && !v.taxYear ? t('form.yearRequired') : undefined,
      confirmMail: v.includeMail && !v.confirmMail ? t('error.mail_confirm_required') : undefined,
    }),
    send: async (req) => {
      await create.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
    errors: moduleErrors,
  })
  const { control, watch } = f.form
  const preset = watch('preset')
  const mail = watch('includeMail')
  const tax = preset === Preset.TAX_ADVISOR
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('form.kind')}
      icon="folder"
      title={t('new.title')}
      submitLabel={t('new.start')}
      submitting={f.submitting}
      onSubmit={f.save}
      error={f.error}
      testId="export-form"
    >
      <SelectCtl<Values, Preset>
        control={control}
        name="preset"
        label={t('new.preset')}
        errors={f.errors}
        description={t(`preset.${presetName(preset)}.hint`)}
        options={[Preset.FULL, Preset.TAX_ADVISOR].map((p) => ({
          id: p,
          label: t(`preset.${presetName(p)}`),
        }))}
      />
      {tax &&
        (years.length > 0 ? (
          <SelectCtl<Values, number>
            control={control}
            name="taxYear"
            label={t('new.year')}
            errors={f.errors}
            options={years.map((y) => ({ id: y, label: String(y) }))}
          />
        ) : (
          <p className={s.hint} data-testid="export-no-years">
            {t('new.noYears')}
          </p>
        ))}
      {tax && years.length === 0 && f.errors.taxYear?.message && (
        <p className={s.fieldError} role="alert">
          {f.errors.taxYear.message}
        </p>
      )}
      <SelectCtl<Values, Lang>
        control={control}
        name="lang"
        label={t('new.lang')}
        errors={f.errors}
        options={[
          { id: Lang.DE, label: 'Deutsch' },
          { id: Lang.EN, label: 'English' },
          { id: Lang.RU, label: 'Русский' },
        ]}
      />
      <div className={s.checks}>
        <CheckCtl<Values> control={control} name="includeHousehold" label={t('new.household')} />
        <CheckCtl<Values> control={control} name="includeFiles" label={t('new.files')} />
        {overview.hasMail && (
          <Controller
            control={control}
            name="includeMail"
            render={({ field }) => (
              <Checkbox
                isSelected={field.value}
                onChange={(on) => {
                  field.onChange(on)
                  if (!on) f.form.setValue('confirmMail', false)
                }}
              >
                {t('new.mail')}
              </Checkbox>
            )}
          />
        )}
        {mail && <MailConfirm t={t} f={f} />}
      </div>
      <p className={s.hint}>{t('new.privacy')}</p>
    </FormDrawer>
  )
}

function MailConfirm({ t, f }: { t: T; f: ObligationForm<Values> }) {
  const err = f.errors.confirmMail?.message
  return (
    <div className={s.confirm}>
      <CheckCtl<Values> control={f.form.control} name="confirmMail" label={t('new.mailConfirm')} />
      {err && (
        <p className={s.fieldError} role="alert" data-testid="export-mail-confirm-error">
          {err}
        </p>
      )}
    </div>
  )
}
