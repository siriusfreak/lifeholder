import { useMemo } from 'react'
import type { components } from '../../../api/gen/finance.ts'
import { enumName } from '../../../api/restShape.ts'
import { useRpcClient } from '../../../api/rpcClient.ts'
import { useShellDeps } from '../../../app/deps.tsx'
import {
  CategorizeScopedRequestSchema,
  CategorizeScopedResponseSchema,
  CategoryService,
  MerchantFieldSchema,
  PreviewCategoryScopeResponseSchema,
} from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
import {
  ImportService,
  type PreviewImportResponse,
} from '../../../gen/lifeholder/finance/v1/imports_pb.ts'
import {
  commitStatement,
  type ImportOutcome,
  type TaxTag,
  uploadStatement,
  type Visibility,
} from '../financeApi.ts'
import { restOf, restRequest } from '../restBridge.ts'

// Category correction scope (the drawer section still renders the REST shape through
// restBridge), «never guess automatically» and the import preview (§9.66):
// internal/finance/catscope*.go, importpreview*.go.
export type CorrectionScope = components['schemas']['CorrectionScope']
export type ScopePreview = components['schemas']['CategoryScopePreview']
export type ScopeResult = components['schemas']['CategoryScopeResult']
export type ImportPreview = PreviewImportResponse
export type { MerchantNoAuto as NoAutoEntry } from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
export type {
  PreviewMatch,
  PreviewRow,
} from '../../../gen/lifeholder/finance/v1/imports_pb.ts'

// The «never guess» field by its short name (merchant, counterparty, iban, …).
export const noAutoField = (f: number) => enumName(MerchantFieldSchema, f)

// Under ['finance'], so every finance.* event refreshes them.
export const catKeys = {
  scope: (txId: string, category: string) => ['finance', 'category-scope', txId, category] as const,
  // A file is told apart by name, size and mtime: picking another file previews again.
  importPreview: (file: File, target: string) =>
    ['finance', 'import-preview', file.name, file.size, file.lastModified, target] as const,
}

export interface ScopedChange {
  category: string
  scope: CorrectionScope
  taxTag?: TaxTag | '' | undefined
  neverAuto?: boolean | undefined
}

export interface CatScopeApi {
  previewScope(txId: string, category: string): Promise<ScopePreview>
  categorizeScoped(txId: string, c: ScopedChange): Promise<ScopeResult>
  previewImport(file: File, accountId?: string): Promise<ImportPreview>
  // The import after a preview, without the rows the person left out.
  commitImport(
    file: File,
    opts: { accountId?: string | undefined; visibility: Visibility; skipRows: number[] },
  ): Promise<ImportOutcome>
}

// The correction scope and the import preview on lifeholder.finance.v1 (the statement goes up
// once, ARCH-V2 §2.5, and the preview and the import name it).
export function useCatScopeApi(): CatScopeApi {
  const { upload } = useShellDeps()
  const rpc = useRpcClient(CategoryService)
  const imports = useRpcClient(ImportService)
  return useMemo<CatScopeApi>(
    () => ({
      async previewScope(id, category) {
        const res = await rpc.previewCategoryScope({ id, category })
        return restOf<ScopePreview>(PreviewCategoryScopeResponseSchema, res)
      },
      async categorizeScoped(id, c) {
        const body: components['schemas']['CategoryScopeRequest'] = {
          category: c.category,
          scope: c.scope,
        }
        if (c.taxTag !== undefined) body.tax_tag = c.taxTag
        if (c.neverAuto !== undefined) body.never_auto = c.neverAuto
        const res = await rpc.categorizeScoped(
          restRequest(CategorizeScopedRequestSchema, { id, ...body }),
        )
        return restOf<ScopeResult>(CategorizeScopedResponseSchema, res)
      },
      async previewImport(file, accountId) {
        const uploadId = await uploadStatement(file, { uploader: upload })
        return imports.previewImport({ uploadId, accountId: accountId || undefined })
      },
      commitImport: (file, { accountId, visibility, skipRows }) =>
        // Always sent after a preview (even empty): it replaces the rows left out when the same
        // file was imported before.
        commitStatement(imports, file, { accountId, visibility, skipRows, uploader: upload }),
    }),
    [rpc, imports, upload],
  )
}
