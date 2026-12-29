import { Time } from '@internationalized/date'
import { TimeField as AriaTimeField, DateInput, DateSegment } from 'react-aria-components'
import './Dates.css'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'

// A typed time of day (hours and minutes, always 24-hour) in the kit's field look, e.g. the quiet
// hours of a notification channel. The value is minutes after local midnight, null while empty.
// Same segments and classes as the kit's DateField.
export function TimeField({
  label,
  optional,
  description,
  errorMessage,
  value,
  onChange,
  testId,
}: FieldTextProps & {
  value: number | null
  onChange: (minutes: number | null) => void
  testId?: string
}) {
  return (
    <AriaTimeField
      hourCycle={24}
      granularity="minute"
      shouldForceLeadingZeros
      value={value == null ? null : new Time(Math.floor(value / 60), value % 60)}
      onChange={(t) => onChange(t ? t.hour * 60 + t.minute : null)}
      isInvalid={errorMessage !== undefined}
      className="kit-field"
      {...(testId ? { 'data-testid': testId } : {})}
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <DateInput className="kit-field-box kit-field-segments">
        {(segment) => <DateSegment segment={segment} className="kit-field-segment" />}
      </DateInput>
      <FieldFoot description={description} errorMessage={errorMessage} />
    </AriaTimeField>
  )
}
