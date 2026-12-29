import { createClient, type Transport } from '@connectrpc/connect'
import type { Category } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { financeKeys } from './keys.ts'

// The category tree (CategoryService.ListCategories) for code in the main bundle (the decision
// cards): the descriptors load with the first call, in the chunk the money pages share.
export async function fetchCategories(transport: Transport): Promise<Category[]> {
  const { CategoryService } = await import('../../gen/lifeholder/finance/v1/categories_pb.ts')
  return (await createClient(CategoryService, transport).listCategories({})).categories
}

// The category tree's one cached query (financeKeys.categories, for the session): the money pages
// and the decision cards share it.
export function categoriesQuery(transport: Transport) {
  return {
    queryKey: financeKeys.categories,
    queryFn: () => fetchCategories(transport),
    staleTime: Number.POSITIVE_INFINITY,
  }
}
