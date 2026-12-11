package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

type Server struct {
	Address           string `yaml:"address,omitempty" json:"address,omitempty"`
	ReadTimeout       int    `yaml:"read_timeout,omitempty" json:"read_timeout,omitempty"`
	WriteTimeout      int    `yaml:"write_timeout,omitempty" json:"write_timeout,omitempty"`
	IdleTimeout       int    `yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
	ReadHeaderTimeout int    `yaml:"read_header_timeout,omitempty" json:"read_header_timeout,omitempty"`
	MaxRequestBytes   int64  `yaml:"max_request_bytes,omitempty" json:"max_request_bytes,omitempty"` // API request body cap
}

// errAddrRenamed is the fix for a config that still uses the key's old name.
var errAddrRenamed = errors.New(`server.addr is now server.address: rename the key`)

// UnmarshalYAML decodes the section strictly, as the rest of the config is decoded, and names the
// key that replaced `addr`, so an old config says how to fix it. It decodes into s, so the keys the
// config leaves out keep their defaults.
func (s *Server) UnmarshalYAML(unmarshal func(any) error) error {

	var keys map[string]any
	if err := unmarshal(&keys); err != nil {
		return err
	}
	if _, found := keys[`addr`]; found {
		return errAddrRenamed
	}

	type plain Server // without this method, so decoding it doesn't recurse
	return unmarshal((*plain)(s))

}

// Start serves until ctx is done, then waits up to shutdownTimeout for in-flight requests.
func (s *Server) Start(ctx context.Context, handler http.Handler, shutdownTimeout time.Duration) error {

	// configure server
	server := &http.Server{
		Addr:              s.Address,
		ReadTimeout:       time.Duration(s.ReadTimeout) * time.Second,
		WriteTimeout:      time.Duration(s.WriteTimeout) * time.Second,
		IdleTimeout:       time.Duration(s.IdleTimeout) * time.Second,
		ReadHeaderTimeout: time.Duration(s.ReadHeaderTimeout) * time.Second,
		Handler:           handler,
	}

	shutdown := make(chan error, 1)
	context.AfterFunc(ctx, func() {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutdown <- server.Shutdown(ctx)
	})

	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	if err := <-shutdown; err != nil {
		return fmt.Errorf("shutdown: http requests: %w", err)
	}

	return nil

}
