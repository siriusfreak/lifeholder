import type { components as Calendar } from '../api/gen/calendar.ts'
import type { components as Documents } from '../api/gen/documents.ts'
import type { components as Drive } from '../api/gen/drive.ts'

// The REST shapes of the MSW handlers that answer the moved services in tests (restBacked.ts):
// fixtures are written as the REST API answers, the contract tests hold RPC to the same answers.
export type DocumentSummary = Documents['schemas']['Document']
export type DocumentList = Documents['schemas']['DocumentList']
export type DocumentFacets = Documents['schemas']['DocumentFacets']
export type RelatedRecord = Documents['schemas']['Related']
export type DriveSettings = Drive['schemas']['DriveSettings']
export type DriveImport = Drive['schemas']['DriveImport']
export type CalendarSettings = Calendar['schemas']['CalendarSettings']
export type WorkdaySummary = Calendar['schemas']['WorkdaySummary']
export type Day = Calendar['schemas']['Day']
export type WorkdaySources = Calendar['schemas']['WorkdaySources']

// Money's fixtures (financeTestServer.ts and the money tests): the REST shapes of api/finance.yaml.
type Finance = import('../api/gen/finance.ts').components['schemas']
export type Account = Finance['Account']
export type Transaction = Finance['Transaction']
export type TransactionList = Finance['TransactionList']
export type Category = Finance['Category']
export type Rule = Finance['Rule']
export type Summary = Finance['Summary']
export type BankStatus = Finance['BankStatus']
export type BankConnection = Finance['BankConnection']
export type Receipt = Finance['Receipt']
export type ReceiptList = Finance['ReceiptList']
export type TxRef = Finance['TxRef']
export type Import = Finance['Import']
export type CategoryQueue = Finance['CategoryQueue']
export type CategoryExplanation = Finance['CategoryExplanation']
export type Reconciliation = Finance['Reconciliation']
export type SavedView = Finance['SavedView']
export type ImportPreview = Finance['ImportPreview']
