package forward

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	v1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
)

type fakePodController struct {
	v1.PodController
}

func (fakePodController) List(string, metav1.ListOptions) (*corev1.PodList, error) {
	return &corev1.PodList{
		Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "test-pod"}}},
	}, nil
}

func TestPortForwardReconnects(t *testing.T) {
	conns := make(chan httpstream.Connection, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, err := httpstream.Handshake(req, w, []string{portforward.PortForwardProtocolV1Name})
		if !assert.NoError(t, err) {
			return
		}
		if conn := spdy.NewResponseUpgrader().UpgradeResponse(w, req, httpstream.NoOpNewStreamHandler); conn != nil {
			conns <- conn
		}
	}))
	defer server.Close()

	nextConn := func() httpstream.Connection {
		select {
		case conn := <-conns:
			return conn
		case <-time.After(10 * time.Second):
			require.FailNow(t, "timed out waiting for a port-forward connection")
			return nil
		}
	}

	restConfig := &rest.Config{
		Host: server.URL,
		TLSClientConfig: rest.TLSClientConfig{
			CAData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}),
		},
	}
	forwarder, err := New(restConfig, fakePodController{}, "test-namespace", "app=test", []string{":5555"})
	require.NoError(t, err)
	require.NoError(t, forwarder.Start())
	defer forwarder.Stop()

	// Lose the connection more than once: a new connection is only made after
	// the previous one was fully set up, including signalling readiness.
	for range 3 {
		require.NoError(t, nextConn().Close())
	}

	conn := nextConn()
	forwarder.Stop()
	select {
	case <-conn.CloseChan():
	case <-time.After(10 * time.Second):
		require.FailNow(t, "connection still open after Stop")
	}
}
