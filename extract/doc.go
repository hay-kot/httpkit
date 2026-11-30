// Package extract reads typed values out of an *http.Request. It uses only the
// standard library.
//
// Every failure is a typed error, such as [*ParamError], so an error middleware
// can pick a status code with errors.As. The Error text of these types holds no
// server internals; the underlying cause, when there is one, is only reachable
// through Unwrap.
package extract
