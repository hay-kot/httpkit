# HttpKit

A tiny HTTP server toolkit for Go. This module is a collection of packages that provide an opinionated approach to building HTTP servers in Go while still allowing you to use your favorite router mux, and middleware.

## Packages

### server

The server package provides an encapsulated HTTP server with support for Graceful Shutdown, and Background Tasks. This is a bring your own mux approach, so you can use any router mux you want.

It also includes some useful helpers when working with HTTP requests and responses.

- Middleware
  - StripTrailingSlash
- JSON Response helper
- Decode JSON (Strict and Non-Strict)
- Signal Shutdown error

### extract

The extract package reads typed values out of a request with typed errors that an error middleware can map to status codes.

- Path parameters: `Path`, `PathInt`, and `PathAs` with any parse func (for example `uuid.Parse`), and `PathBody` and `PathQuery` to read a path parameter and then the body or query string in one call
- JSON bodies: `Body` and `BodyStrict`, or `BodyInto` and `BodyStrictInto` to decode into a value you already have, with a `SetValidator` hook and `Validate()` method support
- Query strings: `Query` decodes into a struct by `query` tag, then `json` tag name, then Go name (keys match without regard to case), or `QueryInto` to keep preset defaults, with any `encoding.TextUnmarshaler`, and the same validator hooks as `Body`. A slice field reads repeated keys (`status=a&status=b`), and a `sep` tag option also splits each value, so `query:"status,sep=,"` reads `status=a,b` too. The option must come last in the tag. A type that implements `QueryUnmarshaler` gets every value of its key, for forms such as comma-separated lists or presence flags

### errchain

The errchain package provides a simple way to handle errors in a chain of handler functions using a custom http.Handler interface that returns an error.

Errchain implements a `ToHandler` method that transforms the custom handler into a standard http.Handler allowing you to mix and match custom handlers with standard http.Handlers and ensures that the custom handler is always compatible with the standard http.Handler interface.

### errtrace

The errtrace packages is intended to work in conjunction with the errchain package. One of the problems with the errchain package is that it can be difficult to trace the error back to the original handler function or core service level function. The errtrace package provides a way to define Traceable errors that provide contextual information like:

- File path (relative or custom)
- Caller function name
- Caller function line number
- Additional message context
- Full wrapped error chain
- Human readable error trace (think stacktrace)

#### Error Trace Examples

`error:` defines a generic error type and not a traceable error.

`trace error:` defines a traceable error type which provides additional context.

_Note: real terminal output is colorized for readability_

```
error:
  failed to do something: error creating user in database
trace error:
  error creating user in database
  cmd/cli/main.go:22  main.ServiceNewUser() -> user repo: error writing to database
trace error:
  error writing to database
  cmd/cli/main.go:12  main.CreateUser() -> wrap: cmd/cli/main.go:10 main.CreateUser: user with id 1 already exists
error:
  cmd/cli/main.go:10 main.CreateUser: user with id 1 already exists
```