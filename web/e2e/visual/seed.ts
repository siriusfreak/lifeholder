// Adds what seed-tax-demo leaves out to a running dev app: bank bookings in the last three months, so
// the money pages (which open on the current month) have rows, and one real PDF (the seed's files
// are stubs pdf.js cannot open) for the document page. All names and IBANs are made up; the account
// IBAN is the demo seed's Anna Sparkasse account, so the bookings land there.
//
// usage (from web/): node e2e/visual/seed.ts --base http://localhost:18640

import { parseArgs } from 'node:util'
import { chromium } from '@playwright/test'
import { storeLocale } from '../storedLocale.ts'
import { visualPdfName } from './routes.ts'

const { values } = parseArgs({
  options: { base: { type: 'string' }, tz: { type: 'string', default: 'Europe/Berlin' } },
})
const base = values.base
if (!base) throw new Error('--base <url of the running app> is required')

const accountIBAN = 'DE02120300000000202051'

type Booking = { day: number; amount: string; credit?: boolean; party: string; text: string }

// One month's bookings; the day is clamped to the month's length.
const month: Booking[] = [
  { day: 1, amount: '3200.00', credit: true, party: 'Muster GmbH', text: 'Gehalt' },
  { day: 3, amount: '1100.00', party: 'Hausverwaltung Beispiel GmbH', text: 'Miete Wohnung' },
  { day: 5, amount: '41.30', party: 'Telekom Deutschland GmbH', text: 'MagentaZuhause' },
  { day: 6, amount: '64.20', party: 'REWE Markt GmbH', text: 'Kartenzahlung REWE Berlin' },
  { day: 9, amount: '12.99', party: 'Netflix International B.V.', text: 'Netflix Abo' },
  { day: 12, amount: '85.00', party: 'Stadtwerke Beispielstadt', text: 'Abschlag Strom' },
  { day: 14, amount: '23.40', party: 'dm-drogerie markt', text: 'Kartenzahlung dm' },
  { day: 17, amount: '49.00', party: 'Deutsche Bahn Fernverkehr', text: 'Deutschlandticket' },
  { day: 20, amount: '112.35', party: 'EDEKA Beispiel', text: 'Kartenzahlung EDEKA' },
  { day: 23, amount: '18.50', party: 'Apotheke am Markt', text: 'Kartenzahlung Apotheke' },
  {
    day: 26,
    amount: '250.00',
    credit: true,
    party: 'Erika Mustermann',
    text: 'Rueckzahlung Urlaub',
  },
  { day: 28, amount: '42.90', party: 'Amazon EU S.a r.l.', text: 'Bestellung 302-0000000-0000000' },
]

// Dates here are calendar days held as UTC midnight, so UTC arithmetic and toISOString are exact.
const iso = (d: Date) => d.toISOString().slice(0, 10)

// The household's day (the server's HOUSEHOLD_TZ, shoot.ts's timezoneId): the SPA opens the money
// pages on that month, so between 00:00 and 01:00/02:00 Berlin on the 1st the UTC day would still
// be in the month before and the opened month would get no bookings.
function householdToday(zone: string, now = new Date()): Date {
  const day = new Intl.DateTimeFormat('en-CA', { timeZone: zone }).format(now)
  return new Date(`${day}T00:00:00Z`)
}
const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;')

// The current month up to today and the two before it.
function bookings(today: Date): { date: string; b: Booking }[] {
  const out: { date: string; b: Booking }[] = []
  for (let back = 2; back >= 0; back--) {
    const y = today.getUTCFullYear()
    const m = today.getUTCMonth() - back
    const last = new Date(Date.UTC(y, m + 1, 0)).getUTCDate()
    for (const b of month) {
      const d = new Date(Date.UTC(y, m, Math.min(b.day, last)))
      if (d <= today) out.push({ date: iso(d), b })
    }
  }
  return out
}

function camt(today: Date): string {
  const id = `visual-${iso(today)}`
  const entries = bookings(today)
    .map(({ date, b }, i) => {
      const party = b.credit
        ? `<Dbtr><Nm>${esc(b.party)}</Nm></Dbtr>`
        : `<Cdtr><Nm>${esc(b.party)}</Nm></Cdtr>`
      return (
        `<Ntry><Amt Ccy="EUR">${b.amount}</Amt><CdtDbtInd>${b.credit ? 'CRDT' : 'DBIT'}</CdtDbtInd>` +
        `<Sts>BOOK</Sts><BookgDt><Dt>${date}</Dt></BookgDt><AcctSvcrRef>${id}-${i}</AcctSvcrRef>` +
        `<NtryDtls><TxDtls><RltdPties>${party}</RltdPties>` +
        `<RmtInf><Ustrd>${esc(b.text)}</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>`
      )
    })
    .join('\n')
  return `<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02"><BkToCstmrStmt><GrpHdr><MsgId>${id}</MsgId></GrpHdr>
<Stmt><Id>${id}</Id><Acct><Id><IBAN>${accountIBAN}</IBAN></Id><Ccy>EUR</Ccy></Acct>
${entries}
</Stmt></BkToCstmrStmt></Document>
`
}

// A one-page invoice rendered by Chromium.
async function invoicePdf(today: Date): Promise<Uint8Array> {
  const browser = await chromium.launch()
  try {
    const page = await browser.newPage()
    await page.setContent(`<body style="font-family:sans-serif;padding:40px">
<h1>Muster Haustechnik GmbH</h1><p>Musterstrasse 1, 10115 Berlin</p>
<h2>Rechnung Nr. V-0042</h2><p>Datum: ${iso(today)}</p>
<table border="1" cellpadding="6" style="border-collapse:collapse">
<tr><th>Position</th><th>Betrag</th></tr>
<tr><td>Wartung Heizung</td><td>200,00 EUR</td></tr>
<tr><td>MwSt 19 %</td><td>38,00 EUR</td></tr>
<tr><td><b>Gesamt</b></td><td><b>238,00 EUR</b></td></tr></table>
<p>Zahlbar innerhalb von 14 Tagen.</p></body>`)
    return await page.pdf({ format: 'A4' })
  } finally {
    await browser.close()
  }
}

async function post(path: string, form: FormData): Promise<string> {
  const res = await fetch(`${base}${path}`, {
    method: 'POST',
    body: form,
    // The CSRF check wants the header and the app's own origin (PUBLIC_ORIGIN).
    headers: { 'X-Lifeholder-CSRF': '1', Origin: base as string },
  })
  const body = await res.text()
  if (!res.ok) throw new Error(`${path}: ${res.status} ${body.slice(0, 300)}`)
  return body
}

// The screenshots and the overflow check read the Russian UI (the longer strings), as before
// English became the default language of a new member.
await storeLocale(base)
console.log('seed: the member stores locale ru')

const today = householdToday(values.tz as string)
const statement = new FormData()
statement.set('file', new Blob([camt(today)], { type: 'application/xml' }), 'visual-recent.xml')
const imported = JSON.parse(await post('/api/finance/imports', statement)) as { imported?: number }
console.log(`seed: recent bookings imported: ${imported.imported ?? '?'}`)

const doc = new FormData()
const pdf = await invoicePdf(today)
doc.set('file', new Blob([pdf as BlobPart], { type: 'application/pdf' }), visualPdfName)
const uploaded = JSON.parse(await post('/api/documents', doc)) as { id: string }
console.log(`seed: document uploaded: ${uploaded.id}`)
