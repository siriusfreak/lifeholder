// Package clock abstracts the current time so time-dependent logic (deadlines, polling windows,
// consent expiry) is testable, and converts the API's calendar days and months
// (lifeholder.common.v1, YYYY-MM-DD and YYYY-MM strings) to day values and back.
//
// Stability: experimental
package clock
