import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.budget.v1 query, for the budget.* and finance.* events. By service name: the
// manifest is in the main bundle, the generated code belongs to the page.
export const budgetKeys = { all: serviceKey('lifeholder.budget.v1.BudgetService') }
