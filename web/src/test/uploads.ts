import { HttpResponse, http } from 'msw'

// The statement files tests upload (POST /api/finance/imports/uploads, ARCH-V2 §2.5), by upload
// id, so the REST-backed ImportService (restBacked.ts) can hand the file to the import handlers.
export const uploads = new Map<string, File>()

async function upload({ request }: { request: Request }) {
  const file = (await request.formData()).get('file')
  if (!(file instanceof File))
    return HttpResponse.json({ title: 'no file', status: 400 }, { status: 400 })
  const id = crypto.randomUUID()
  uploads.set(id, file)
  return HttpResponse.json({ id, filename: file.name, size: file.size }, { status: 201 })
}

export const uploadHandler = http.post('*/api/finance/imports/uploads', upload)

// Broker files (POST /api/invest/imports/uploads), for the REST-backed InvestService.
export const investUploadHandler = http.post('*/api/invest/imports/uploads', upload)

// The HiBob «My time off» export (POST /api/calendar/sources/hibob-file/uploads), for the
// REST-backed CalendarService.
export const hibobUploadHandler = http.post('*/api/calendar/sources/hibob-file/uploads', upload)

// The generic upload endpoint (POST /api/uploads, ADR 0001 §9): a token instead of an id; the
// time-off export goes up here since R2 wave 6 (X8).
async function genericUpload({ request }: { request: Request }) {
  const file = (await request.formData()).get('file')
  if (!(file instanceof File))
    return HttpResponse.json({ title: 'no file', status: 400 }, { status: 400 })
  const token = `tok-${crypto.randomUUID()}`
  uploads.set(token, file)
  return HttpResponse.json({ token, name: file.name, size: file.size }, { status: 201 })
}

export const genericUploadHandler = http.post('*/api/uploads', genericUpload)
