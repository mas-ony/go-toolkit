// Package basename holds what the toolkit makes of the last element of a
// path: Last, which cuts a supplied name down to it, and NamesNoFile, the
// rule for which results of filepath.Base name no file at all.
//
// fileutil stores an upload under what Last leaves of its name, and email
// and telegram send a file under it, each with a fallback name of its own
// for a name Last leaves nothing of. xlsx refuses a hyperlink whose target
// ends in no file, and asks NamesNoFile itself, because it keeps the rest
// of the target and its last element untrimmed. They all ask the same
// question, so it is answered in one place. Two copies of the answer agree
// only until one of them is edited, and nothing reports the moment they
// stop.
//
// The package is internal because none of it is a contract with a
// service. It is the toolkit agreeing with itself, and its API moves
// whenever a caller needs it to.
package basename
