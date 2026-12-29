// Package invest is invest's extension point for brokers (X5): the source a broker plugin
// contributes (BrokerSource: the API feed of its statements, the reader of its files), the batch a
// reader produces, the Flex Web Service's errors and ranges the sync plans with the statements its
// reader produces (FlexStatement), and the reader of an employee share plan's files (PlanReader)
// with the records it reads. The capital-tax types stay unpublished (§8).
//
// Its declarations moved here from internal/invest (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package invest
