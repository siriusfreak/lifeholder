// pdf.js, loaded on first use so the main bundle stays small. The ES build (not legacy) with its
// worker bundled by Vite as a same-origin asset: the CSP's script-src 'self' (worker-src falls back
// to it) allows it, no blob: worker, and the PDF is drawn on a canvas, never framed.
import type * as PdfJs from 'pdfjs-dist'

export type PdfJsModule = typeof PdfJs
export type PdfDocument = PdfJs.PDFDocumentProxy
export type PdfPage = PdfJs.PDFPageProxy
export type PdfLoadingTask = PdfJs.PDFDocumentLoadingTask

// Where scripts/pdfjs-assets.mjs puts the decoders (web/public/pdfjs → /pdfjs/).
export const PDFJS_ASSETS = '/pdfjs/'

let loading: Promise<PdfJsModule> | null = null

export function loadPdfJs(): Promise<PdfJsModule> {
  loading ??= Promise.all([
    import('pdfjs-dist'),
    import('pdfjs-dist/build/pdf.worker.min.mjs?url'),
  ]).then(([pdfjs, worker]) => {
    pdfjs.GlobalWorkerOptions.workerSrc = worker.default
    return pdfjs
  })
  loading.catch(() => {
    loading = null
  })
  return loading
}

// Opens a same-origin URL; the browser sends the session cookie (Envoy adds the token). pdf.js
// streams the response and parses as bytes arrive; pages are rendered on demand.
export function openPdf(pdfjs: PdfJsModule, url: string): PdfLoadingTask {
  return pdfjs.getDocument({
    url: new URL(url, window.location.href).href,
    // The content endpoint does not serve ranges; one streamed request is all it takes.
    disableRange: true,
    enableXfa: false,
    // No WebAssembly (the CSP has no 'wasm-unsafe-eval'): JBIG2/CCITT fax (black-and-white scans)
    // and JPEG 2000 use pdf.js's pure-JS decoders, copied to /pdfjs/ by scripts/pdfjs-assets.mjs.
    useWasm: false,
    wasmUrl: new URL(PDFJS_ASSETS, window.location.href).href,
  })
}
