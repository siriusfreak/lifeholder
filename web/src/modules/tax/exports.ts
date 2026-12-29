import { defaultBaseUrl } from '../../api/client.ts'

// The sheet's CSV download and printable page stay plain HTTP (ARCH-V2 §2.5): same-origin links
// the server builds in the viewer's scope.
export function exportUrl(year: number, format: 'csv' | 'html'): string {
  return `${defaultBaseUrl()}/tax/years/${year}/sheet.${format}`
}
