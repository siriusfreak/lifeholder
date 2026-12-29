import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { MeSchema, Locale as ProtoLocale } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { localeUpdate, meLocale } from './me.ts'

// A locale the deprecated enum cannot name travels as locale_tag (ADR 0009 §3, I4).
describe('the UI language on the profile', () => {
  it('sends the tag, with the enum beside it for en and ru', () => {
    expect(localeUpdate('de')).toEqual({ localeTag: 'de' })
    expect(localeUpdate('ru')).toEqual({ locale: ProtoLocale.RU, localeTag: 'ru' })
    expect(localeUpdate('en')).toEqual({ locale: ProtoLocale.EN, localeTag: 'en' })
  })

  it('reads de from the tag and en and ru from the enum', () => {
    expect(meLocale(create(MeSchema, { localeTag: 'de', locale: ProtoLocale.EN }))).toBe('de')
    expect(meLocale(create(MeSchema, { localeTag: 'ru', locale: ProtoLocale.EN }))).toBe('en')
    expect(meLocale(create(MeSchema, { localeTag: 'nl', locale: ProtoLocale.RU }))).toBe('ru')
    expect(meLocale(undefined)).toBeUndefined()
  })
})
