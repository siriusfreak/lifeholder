// Package taxbescheid is the tax module of the Steuerbescheid check (ARCHITECTURE.md §9.37, ARCH
// §4.3): it owns tax_notices and tax_notice_payments with their evidence links, and follows the
// visibility of the documents and bookings behind them (NoticeDerived, NoticePaymentDerived). The
// tax core reads and writes the notices through port.Store and keeps the parsing, the comparison
// with its calculation, the payment check and the simulator.
package taxbescheid
