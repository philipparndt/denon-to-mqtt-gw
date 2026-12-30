package denon

import (
	"context"
	"fmt"
	"github.com/philipparndt/go-logger"
	"github.com/philipparndt/mqtt-gateway/mqtt"
	"net"
	"strconv"
	"strings"
	"time"
)

var state Message = Message{
	Power:     "",
	Volume:    0,
	VolumeMax: 0,
}

const PWR = "PW"
const MAIN_VOLUME = "MV"
const MAIN_VOLUME_MAX = "MVMAX"

func parseStringToFloat(input string) (float64, error) {
	// Remove non-numeric characters from the string
	numericPart := strings.TrimLeftFunc(input, func(r rune) bool {
		return !('0' <= r && r <= '9' || r == '.')
	})

	// If there's a single digit after "MV", consider it as a decimal point
	if strings.HasPrefix(input, "MV") && len(numericPart) > 2 {
		numericPart = numericPart[0:2] + "." + numericPart[2:]
	}

	// Convert the remaining string to a float
	result, err := strconv.ParseFloat(numericPart, 32)
	if err != nil {
		return 0, err
	}

	return result, nil
}

func GetState() Message {
	return state
}

const dialTimeout = 10 * time.Second

// Wait between connection attempts, doubled up to the maximum.
var (
	minReconnectDelay = 1 * time.Second
	maxReconnectDelay = 30 * time.Second
)

var publish = func(message Message) {
	mqtt.PublishJSON("state", message)
}

// Start connects to the receiver in the background and keeps the connection
// up until ctx is done. The receiver drops it now and then, e.g. on a network
// hiccup or when another client connects.
func Start(ctx context.Context, servAddr string) {
	go run(ctx, servAddr)
}

func run(ctx context.Context, servAddr string) {
	delay := minReconnectDelay
	for ctx.Err() == nil {
		established, err := connectAndRead(ctx, servAddr)
		if ctx.Err() != nil {
			return
		}
		if established {
			delay = minReconnectDelay
		}
		logger.Error("Connection to the receiver lost, reconnecting", "error", err, "delay", delay)

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, maxReconnectDelay)
	}
}

// connectAndRead handles one connection until it fails. established reports
// whether the receiver sent anything: one that accepts and drops connections
// must not reset the reconnect delay.
func connectAndRead(ctx context.Context, servAddr string) (established bool, err error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	connection, err := dialer.DialContext(ctx, "tcp", servAddr)
	if err != nil {
		return false, err
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { connection.Close() })
	defer stop()
	logger.Info("Connected to the receiver", "address", servAddr)

	// Also after a reconnect: a change during the outage was not reported.
	for _, command := range []string{PWR, MAIN_VOLUME_MAX, MAIN_VOLUME} {
		if _, err := connection.Write([]byte(command + "?\r")); err != nil {
			return false, err
		}
	}

	reply := make([]byte, 1024)
	var pending string
	for {
		n, err := connection.Read(reply)
		if err != nil {
			return established, err
		}
		established = true

		var lines []string
		lines, pending = splitReplies(pending, reply[:n])

		notify := false
		for _, line := range lines {
			if handleReply(line) {
				notify = true
			}
		}

		if notify {
			publish(state)
		}
	}
}

// splitReplies appends data to pending and returns the complete, \r-terminated
// replies. A reply cut off by the end of a read stays pending for the next one.
func splitReplies(pending string, data []byte) ([]string, string) {
	parts := strings.Split(pending+string(data), "\r")
	return parts[:len(parts)-1], parts[len(parts)-1]
}

// handleReply applies one reply from the receiver to state and reports whether
// it changed something worth publishing.
func handleReply(reply string) bool {
	trimmed := strings.TrimSpace(reply)
	if trimmed == "PWON" {
		state.Power = "ON"
		logger.Info("Power is on")
		return true
	} else if trimmed == "PWSTANDBY" {
		state.Power = "STANDBY"
		logger.Info("Power is in standby")
		return true
	} else if strings.HasPrefix(trimmed, "MVMAX") {
		float, err := parseStringToFloat(trimmed)
		if err == nil {
			logger.Info(fmt.Sprintf("Max Volume is %f", float))
			state.VolumeMax = float
			return true
		}
		logger.Error("Error parsing volume:", err.Error())
	} else if strings.HasPrefix(trimmed, "MV") {
		float, err := parseStringToFloat(trimmed)
		if err == nil {
			logger.Info(fmt.Sprintf("Volume is %f", float))
			state.Volume = float
			return true
		}
		logger.Error("Error parsing volume:", err.Error())
	}
	return false
}
