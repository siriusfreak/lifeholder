// Package invest imports broker activity (IBKR Flex, Trade Republic CSV, EquatePlus plan files,
// broker PDFs) into broker events and positions. The brokers are plugins (plugins/ibkr,
// plugins/traderepublic, plugins/equateplus) that contribute a BrokerSource (brokers.go); invest
// keeps the accounts, the connections, the jobs, the ledger and every import's route and RPC.
package invest
