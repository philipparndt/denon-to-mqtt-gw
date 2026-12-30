package denon

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"
)

// fakeReceiver answers the initial queries of one connection with replies.
func fakeReceiver(t *testing.T, listener net.Listener, replies string) *net.TCPConn {
	t.Helper()
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	connection, err := listener.Accept()
	if err != nil {
		t.Fatalf("no connection from the bridge: %v", err)
	}
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(connection)
	for _, want := range []string{"PW?\r", "MVMAX?\r", "MV?\r"} {
		if got, err := reader.ReadString('\r'); err != nil || got != want {
			t.Fatalf("query = %q (%v), want %q", got, err, want)
		}
	}
	if _, err := connection.Write([]byte(replies)); err != nil {
		t.Fatal(err)
	}
	return connection.(*net.TCPConn)
}

func startBridge(t *testing.T, address string) <-chan Message {
	t.Helper()
	state = Message{}
	messages := make(chan Message, 10)
	oldPublish, oldMin, oldMax := publish, minReconnectDelay, maxReconnectDelay
	publish = func(message Message) { messages <- message }
	minReconnectDelay, maxReconnectDelay = 10*time.Millisecond, 20*time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx, address)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		publish, minReconnectDelay, maxReconnectDelay = oldPublish, oldMin, oldMax
	})
	return messages
}

func expectPower(t *testing.T, messages <-chan Message, want string) {
	t.Helper()
	select {
	case message := <-messages:
		if message.Power != want {
			t.Fatalf("power = %q, want %q", message.Power, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no message, want power %q", want)
	}
}

// The process used to exit on "connection reset by peer" (2026-12-29).
func TestReconnectsAfterResetAndReadsTheStateAgain(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	messages := startBridge(t, listener.Addr().String())

	// The connection dies in the middle of a reply.
	first := fakeReceiver(t, listener, "PWON\rPWST")
	expectPower(t, messages, "ON")
	first.SetLinger(0) // close with a reset
	first.Close()

	// The receiver was turned off during the outage.
	second := fakeReceiver(t, listener, "PWSTANDBY\r")
	defer second.Close()
	expectPower(t, messages, "STANDBY")
}

func TestKeepsTryingWhileTheReceiverIsUnreachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	messages := startBridge(t, address)
	time.Sleep(50 * time.Millisecond)

	listener, err = net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	connection := fakeReceiver(t, listener, "PWON\r")
	defer connection.Close()
	expectPower(t, messages, "ON")
}
