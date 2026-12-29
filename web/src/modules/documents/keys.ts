import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// The services the documents pages read, by name: the manifest is in the main bundle, the
// generated code loads with the pages.
export const documentsRpcKey: QueryKey = serviceKey('lifeholder.documents.v1.DocumentService')
export const driveRpcKey: QueryKey = serviceKey('lifeholder.drive.v1.DriveService')
export const calendarRpcKey: QueryKey = serviceKey('lifeholder.calendar.v1.CalendarService')
