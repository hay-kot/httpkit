package server_test

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/hay-kot/httpkit/errchain"
	"github.com/hay-kot/httpkit/extract"
	"github.com/hay-kot/httpkit/server"
)

var errNotFound = errors.New("not found")

// fieldErrors stands in for a validation library's error type, such as
// criterio.FieldErrors.
type fieldErrors map[string]string

func (fe fieldErrors) Error() string { return "validation failed" }

type createItem struct {
	Name string `json:"name"`
}

func (c createItem) Validate() error {
	if c.Name == "" {
		return fieldErrors{"name": "is required"}
	}
	return nil
}

func ExampleErrorHandler() {
	logs := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})

	validation := func(err error) (*server.ErrorBuilder, bool) {
		var fe fieldErrors
		if !errors.As(err, &fe) {
			return nil, false
		}
		return server.Err(err).Status(http.StatusUnprocessableEntity).Msg("invalid request").Data(fe), true
	}

	notFound := func(err error) (*server.ErrorBuilder, bool) {
		if !errors.Is(err, errNotFound) {
			return nil, false
		}
		return server.Err(err).Status(http.StatusNotFound).Msg("item not found"), true
	}

	chain := errchain.New(server.ErrorHandler(
		server.WithErrorMappers(validation, notFound, server.RequestErrorMapper),
		server.WithErrorLogger(logs),
	))

	mux := http.NewServeMux()
	mux.Handle("GET /items/{id}", chain.ToHandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		id, err := extract.PathInt(r, "id")
		if err != nil {
			return err
		}
		if id != 1 {
			return fmt.Errorf("get item %d: %w", id, errNotFound)
		}
		return server.JSON(w, http.StatusOK, map[string]int{"id": id})
	}))
	mux.Handle("POST /items", chain.ToHandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		item, err := extract.Body[createItem](r)
		if err != nil {
			return err
		}
		return server.JSON(w, http.StatusCreated, item)
	}))
	mux.Handle("GET /fail", chain.ToHandlerFunc(func(http.ResponseWriter, *http.Request) error {
		return errors.New("database is down")
	}))

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/items/2", nil),
		httptest.NewRequest(http.MethodGet, "/items/abc", nil),
		httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":""}`)),
		httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":5}`)),
		httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":`)),
		httptest.NewRequest(http.MethodGet, "/fail", nil),
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		fmt.Println(rec.Code, strings.TrimSpace(rec.Body.String()))
	}

	// Output:
	// level=INFO msg="request error" method=GET path=/items/2 status=404 error="get item 2: not found"
	// 404 {"message":"item not found","statusCode":404}
	// level=INFO msg="request error" method=GET path=/items/abc status=400 error="invalid path parameter \"id\": invalid value"
	// 400 {"message":"invalid path parameter \"id\": invalid value","statusCode":400}
	// level=INFO msg="request error" method=POST path=/items status=422 error="validation failed"
	// 422 {"message":"invalid request","statusCode":422,"data":{"name":"is required"}}
	// level=INFO msg="request error" method=POST path=/items status=422 error="invalid request body"
	// 422 {"message":"invalid request","statusCode":422,"data":{"name":"must be a string"}}
	// level=INFO msg="request error" method=POST path=/items status=400 error="invalid request body"
	// 400 {"message":"invalid request body","statusCode":400}
	// level=ERROR msg="request error" method=GET path=/fail status=500 error="database is down"
	// 500 {"message":"internal server error","statusCode":500}
}
