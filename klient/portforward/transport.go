/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package portforward

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/httpstream"
	streamspdy "k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/transport/spdy"
)

// cancelableTransport is used for one upgrade request. client-go's SPDY
// transport observes context during dialing, but not while reading the upgrade
// response. Keep ownership of the socket so cancellation can interrupt both
// the handshake and the established session, even without a context deadline.
type cancelableTransport struct {
	ctx  context.Context
	base *streamspdy.SpdyRoundTripper
	conn net.Conn
}

func newTransport(ctx context.Context, config *rest.Config) (http.RoundTripper, spdy.Upgrader, error) {
	tlsConfig, err := rest.TLSConfigFor(config)
	if err != nil {
		return nil, nil, err
	}
	proxy := config.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	base, err := streamspdy.NewRoundTripperWithConfig(streamspdy.RoundTripperConfig{TLS: tlsConfig, Proxier: proxy, PingPeriod: 5 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	transport := &cancelableTransport{ctx: ctx, base: base}
	wrapped, err := rest.HTTPWrappersForConfig(config, transport)
	return wrapped, transport, err
}

func (t *cancelableTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(t.ctx)
	req.Header.Add(httpstream.HeaderConnection, httpstream.HeaderUpgrade)
	req.Header.Add(httpstream.HeaderUpgrade, streamspdy.HeaderSpdy31)
	conn, err := t.base.Dial(req)
	if err != nil {
		return nil, err
	}
	t.conn = conn
	context.AfterFunc(t.ctx, func() { _ = conn.Close() })
	response, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return response, nil
}

func (t *cancelableTransport) NewConnection(response *http.Response) (httpstream.Connection, error) {
	connection := strings.ToLower(response.Header.Get(httpstream.HeaderConnection))
	upgrade := strings.ToLower(response.Header.Get(httpstream.HeaderUpgrade))
	if response.StatusCode != http.StatusSwitchingProtocols || !strings.Contains(connection, "upgrade") || !strings.Contains(upgrade, strings.ToLower(streamspdy.HeaderSpdy31)) {
		defer t.conn.Close()
		// Reuse client-go's decoding of API errors from failed upgrades.
		return t.base.NewConnection(response)
	}
	conn, err := streamspdy.NewClientConnectionWithPings(t.conn, 5*time.Second)
	if err != nil {
		_ = t.conn.Close()
	}
	return conn, err
}
