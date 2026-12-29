// A stand-in for pdf.js in tests (jsdom has no canvas): documents of fixed-size pages whose text
// items are given, a recording render, and a TextLayer that writes one span per item. Used through
// vi.mock('…/viewer/pdfjs.ts').

export interface FakePdfOptions {
  // Text items per page.
  pages: string[][]
  // Rejects getDocument's promise with this error.
  fail?: Error
}

export interface FakePdf {
  module: unknown
  rendered: { page: number; scale: number; rotation: number }[]
  urls: string[]
}

const W = 600
const H = 800

export function createFakePdfJs(opts: FakePdfOptions): FakePdf {
  const rendered: FakePdf['rendered'] = []
  const urls: string[] = []
  const viewport = (scale: number, rotation: number) => {
    const side = rotation % 180 !== 0
    return {
      width: (side ? H : W) * scale,
      height: (side ? W : H) * scale,
      scale,
      rotation,
      rawDims: { pageWidth: W, pageHeight: H, pageX: 0, pageY: 0 },
    }
  }
  const page = (n: number) => ({
    rotate: 0,
    getViewport: ({ scale, rotation = 0 }: { scale: number; rotation?: number }) =>
      viewport(scale, rotation),
    render: ({ viewport: vp }: { viewport: { scale: number; rotation: number } }) => {
      rendered.push({ page: n, scale: vp.scale, rotation: vp.rotation })
      return { promise: Promise.resolve(), cancel() {} }
    },
    getTextContent: async () => ({
      items: (opts.pages[n - 1] ?? []).map((str) => ({ str, hasEOL: true })),
    }),
    streamTextContent: () => ({ fakePage: n }),
  })
  const doc = {
    numPages: opts.pages.length,
    getPage: async (n: number) => page(n),
  }
  class TextLayer {
    textDivs: HTMLElement[] = []
    #container: HTMLElement
    #page: number
    constructor(p: { textContentSource: { fakePage: number }; container: HTMLElement }) {
      this.#container = p.container
      this.#page = p.textContentSource.fakePage
    }
    async render() {
      for (const s of opts.pages[this.#page - 1] ?? []) {
        const span = document.createElement('span')
        span.textContent = s
        this.#container.append(span)
        this.textDivs.push(span)
      }
    }
    cancel() {}
  }
  const module = {
    GlobalWorkerOptions: {},
    TextLayer,
    getDocument: ({ url }: { url: string }) => {
      urls.push(url)
      return {
        promise: opts.fail ? Promise.reject(opts.fail) : Promise.resolve(doc),
        onProgress: undefined,
        destroy: async () => {},
      }
    },
  }
  return { module, rendered, urls }
}
