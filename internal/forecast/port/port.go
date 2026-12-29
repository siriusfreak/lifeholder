// Package port is what other modules may import from forecast (§9.7). Nothing reads the forecast
// yet; the constants name what the module creates elsewhere so other modules can recognise it.
package port

// TaskKeyPrefix starts the dedupe key of the «мало денег на счёте» to-dos the forecast opens
// (forecast.low:<account id>:<episode>).
const TaskKeyPrefix = "forecast.low:"
