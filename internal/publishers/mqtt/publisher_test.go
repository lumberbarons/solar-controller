package mqtt

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/sirupsen/logrus"
)

// Mock implementation of mqtt.Token
type MockToken struct {
	waitResult  bool
	errorResult error
	waitTimeout time.Duration // Duration passed to WaitTimeout
}

func (m *MockToken) Wait() bool {
	return m.waitResult
}

func (m *MockToken) WaitTimeout(timeout time.Duration) bool {
	m.waitTimeout = timeout
	return m.waitResult
}

func (m *MockToken) Error() error {
	return m.errorResult
}

func (m *MockToken) Done() <-chan struct{} {
	return nil
}

// Mock implementation of mqtt.Client
type MockMQTTClient struct {
	connectToken    *MockToken
	publishToken    *MockToken
	disconnectCalls int
	publishCalls    []PublishCall
}

type PublishCall struct {
	Topic   string
	QoS     byte
	Payload string
}

func (m *MockMQTTClient) IsConnected() bool {
	return true
}

func (m *MockMQTTClient) IsConnectionOpen() bool {
	return true
}

func (m *MockMQTTClient) Connect() mqtt.Token {
	return m.connectToken
}

func (m *MockMQTTClient) Disconnect(_ uint) {
	m.disconnectCalls++
}

func (m *MockMQTTClient) Publish(topic string, qos byte, _ bool, payload interface{}) mqtt.Token {
	m.publishCalls = append(m.publishCalls, PublishCall{
		Topic:   topic,
		QoS:     qos,
		Payload: payload.(string),
	})
	return m.publishToken
}

func (m *MockMQTTClient) Subscribe(_ string, _ byte, _ mqtt.MessageHandler) mqtt.Token {
	return nil
}

func (m *MockMQTTClient) SubscribeMultiple(_ map[string]byte, _ mqtt.MessageHandler) mqtt.Token {
	return nil
}

func (m *MockMQTTClient) Unsubscribe(_ ...string) mqtt.Token {
	return nil
}

func (m *MockMQTTClient) AddRoute(_ string, _ mqtt.MessageHandler) {
}

func (m *MockMQTTClient) OptionsReader() mqtt.ClientOptionsReader {
	return mqtt.ClientOptionsReader{}
}

func TestMain(m *testing.M) {
	// Suppress log output during tests without mutating the global level
	origOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	code := m.Run()
	logrus.SetOutput(origOutput)
	os.Exit(code)
}

func TestNewPublisher_Disabled(t *testing.T) {
	config := &Configuration{
		Enabled: false,
		Host:    "tcp://localhost:1883",
	}

	pub, err := NewPublisher(config)
	if err != nil {
		t.Fatalf("Expected no error for disabled publisher, got: %v", err)
	}

	if pub.client != nil {
		t.Error("Expected nil client for disabled publisher")
	}

	if pub.topicPrefix != "" {
		t.Errorf("Expected empty topic prefix for disabled publisher, got: %s", pub.topicPrefix)
	}
}

func TestNewPublisher_MissingHost(t *testing.T) {
	config := &Configuration{
		Enabled: true,
		Host:    "",
	}

	pub, err := NewPublisher(config)
	if err != nil {
		t.Fatalf("Expected no error for missing host (returns empty publisher), got: %v", err)
	}

	if pub.client != nil {
		t.Error("Expected nil client when host is missing")
	}

	if pub.topicPrefix != "" {
		t.Errorf("Expected empty topic prefix when host is missing, got: %s", pub.topicPrefix)
	}
}

func TestResolveTopicPrefix(t *testing.T) {
	tests := []struct {
		name           string
		configPrefix   string
		expectedPrefix string
	}{
		{
			name:           "Use config when provided",
			configPrefix:   "config-prefix",
			expectedPrefix: "config-prefix",
		},
		{
			name:           "Use default when config empty",
			configPrefix:   "",
			expectedPrefix: "solar",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := resolveTopicPrefix(tt.configPrefix)
			if result != tt.expectedPrefix {
				t.Errorf("resolveTopicPrefix(%q) = %q, want %q",
					tt.configPrefix, result, tt.expectedPrefix)
			}
		})
	}
}

func TestPublish_DisabledPublisher(t *testing.T) {
	pub := &Publisher{
		client:      nil,
		topicPrefix: "",
	}

	// Should not panic and client should remain nil (no side effects)
	pub.Publish("test/topic", "test payload")

	if pub.client != nil {
		t.Error("Expected client to remain nil after publishing to disabled publisher")
	}
}

func TestPublish_TopicFormation(t *testing.T) {
	mockClient := &MockMQTTClient{
		publishToken: &MockToken{
			waitResult: true,
		},
	}

	pub := &Publisher{
		client:      mockClient,
		topicPrefix: "solar",
	}

	pub.Publish("device-1/epever/battery-voltage", `{"value":12.5}`)

	if len(mockClient.publishCalls) != 1 {
		t.Fatalf("Expected 1 publish call, got: %d", len(mockClient.publishCalls))
	}

	expectedTopic := "solar/device-1/epever/battery-voltage"
	if mockClient.publishCalls[0].Topic != expectedTopic {
		t.Errorf("Expected topic %s, got: %s", expectedTopic, mockClient.publishCalls[0].Topic)
	}

	if mockClient.publishCalls[0].Payload != `{"value":12.5}` {
		t.Errorf("Expected payload '{\"value\":12.5}', got: %s", mockClient.publishCalls[0].Payload)
	}

	if mockClient.publishCalls[0].QoS != 0 {
		t.Errorf("Expected QoS 0, got: %d", mockClient.publishCalls[0].QoS)
	}
}

func TestPublish_Timeout(t *testing.T) {
	mockClient := &MockMQTTClient{
		publishToken: &MockToken{
			waitResult: false, // Simulate timeout
		},
	}

	pub := &Publisher{
		client:      mockClient,
		topicPrefix: "solar",
	}

	var buf bytes.Buffer
	origOutput := logrus.StandardLogger().Out
	logrus.SetOutput(&buf)
	defer logrus.SetOutput(origOutput)

	pub.Publish("test/topic", "payload")

	if mockClient.publishToken.waitTimeout != 5*time.Second {
		t.Errorf("Expected WaitTimeout to be called with 5s, got: %v", mockClient.publishToken.waitTimeout)
	}

	if len(mockClient.publishCalls) != 1 {
		t.Errorf("Expected 1 publish call, got: %d", len(mockClient.publishCalls))
	}

	if !strings.Contains(buf.String(), "timeout waiting for publish for test/topic collector") {
		t.Errorf("Expected timeout log message, got: %s", buf.String())
	}
}

func TestPublish_Error(t *testing.T) {
	mockClient := &MockMQTTClient{
		publishToken: &MockToken{
			waitResult:  true,
			errorResult: mqtt.ErrNotConnected,
		},
	}

	pub := &Publisher{
		client:      mockClient,
		topicPrefix: "solar",
	}

	var buf bytes.Buffer
	origOutput := logrus.StandardLogger().Out
	logrus.SetOutput(&buf)
	defer logrus.SetOutput(origOutput)

	// Should log error but not panic
	pub.Publish("test/topic", "payload")

	if len(mockClient.publishCalls) != 1 {
		t.Errorf("Expected 1 publish call, got: %d", len(mockClient.publishCalls))
	}

	if !strings.Contains(buf.String(), "failed to publish: "+mqtt.ErrNotConnected.Error()) {
		t.Errorf("Expected publish failure log containing %v, got: %s", mqtt.ErrNotConnected, buf.String())
	}
}

func TestPublish_MultipleMessages(t *testing.T) {
	mockClient := &MockMQTTClient{
		publishToken: &MockToken{
			waitResult: true,
		},
	}

	pub := &Publisher{
		client:      mockClient,
		topicPrefix: "solar",
	}

	messages := []struct {
		topic   string
		payload string
	}{
		{"device-1/epever/battery-voltage", `{"value":12.5}`},
		{"device-1/epever/battery-current", `{"value":3.2}`},
		{"device-1/epever/battery-soc", `{"value":85}`},
	}

	for _, msg := range messages {
		pub.Publish(msg.topic, msg.payload)
	}

	if len(mockClient.publishCalls) != len(messages) {
		t.Fatalf("Expected %d publish calls, got: %d", len(messages), len(mockClient.publishCalls))
	}

	for i, msg := range messages {
		expectedTopic := "solar/" + msg.topic
		if mockClient.publishCalls[i].Topic != expectedTopic {
			t.Errorf("Message %d: expected topic %s, got: %s", i, expectedTopic, mockClient.publishCalls[i].Topic)
		}
		if mockClient.publishCalls[i].Payload != msg.payload {
			t.Errorf("Message %d: expected payload %s, got: %s", i, msg.payload, mockClient.publishCalls[i].Payload)
		}
	}
}

func TestClose_NilClient_DoesNotPanic(_ *testing.T) {
	pub := &Publisher{
		client: nil,
	}

	// Should not panic
	pub.Close()
}

func TestClose_ValidPublisher(t *testing.T) {
	mockClient := &MockMQTTClient{}

	pub := &Publisher{
		client:      mockClient,
		topicPrefix: "solar",
	}

	pub.Close()

	if mockClient.disconnectCalls != 1 {
		t.Errorf("Expected 1 disconnect call, got: %d", mockClient.disconnectCalls)
	}
}

func TestCredentialsOverPlaintext(t *testing.T) {
	tests := []struct {
		name   string
		config Configuration
		want   bool
	}{
		{
			name:   "credentials with plaintext mqtt scheme",
			config: Configuration{Host: "mqtt://broker:1883", Username: "user", Password: "pass"},
			want:   true,
		},
		{
			name:   "credentials with plaintext tcp scheme",
			config: Configuration{Host: "tcp://broker:1883", Password: "pass"},
			want:   true,
		},
		{
			name:   "credentials with ssl scheme",
			config: Configuration{Host: "ssl://broker:8883", Username: "user", Password: "pass"},
			want:   false,
		},
		{
			name:   "credentials with mqtts scheme",
			config: Configuration{Host: "mqtts://broker:8883", Username: "user", Password: "pass"},
			want:   false,
		},
		{
			name:   "credentials with wss scheme",
			config: Configuration{Host: "wss://broker:443", Username: "user", Password: "pass"},
			want:   false,
		},
		{
			name:   "no credentials with plaintext scheme",
			config: Configuration{Host: "mqtt://broker:1883"},
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := credentialsOverPlaintext(&tt.config); got != tt.want {
				t.Errorf("credentialsOverPlaintext() = %v, want %v", got, tt.want)
			}
		})
	}
}
