package gotwilio

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	testAccount = "AC123"
	testToken   = "secret"
	testFrom    = "+15005550006"
	testTo      = "+19135551234"
)

// newTestTwilio returns a client of a fake Twilio that answers with status and
// body, and the form of the last request that it received.
func newTestTwilio(t *testing.T, path string, status int, body string) (*Twilio, *url.Values) {
	t.Helper()
	form := new(url.Values)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if account, token, _ := r.BasicAuth(); r.Method != http.MethodPost || r.URL.Path != "/Accounts/"+testAccount+path || account != testAccount || token != testToken {
			t.Errorf("unexpected request %s %s of %q", r.Method, r.URL.Path, account)
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		*form = r.PostForm
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	client := NewTwilioClient(testAccount, testToken)
	client.BaseUrl = server.URL
	return client, form
}

func wantForm(t *testing.T, got url.Values, want map[string]string) {
	t.Helper()
	for key, value := range want {
		if got.Get(key) != value {
			t.Errorf("%s = %q, want %q", key, got.Get(key), value)
		}
	}
	if len(got) != len(want) {
		t.Errorf("form = %v, want only %v", got, want)
	}
}

func TestSendMessages(t *testing.T) {
	for _, test := range []struct {
		name string
		send func(*Twilio) (*SmsResponse, *Exception, error)
		want map[string]string
	}{
		{
			name: "SMS",
			send: func(c *Twilio) (*SmsResponse, *Exception, error) { return c.SendSMS(testFrom, testTo, "hi", "", "") },
			want: map[string]string{"From": testFrom, "To": testTo, "Body": "hi"},
		},
		{
			name: "SMS with Copilot",
			send: func(c *Twilio) (*SmsResponse, *Exception, error) {
				return c.SendSMSWithCopilot("MG1", testTo, "hi", "https://example.com/status", "AP1")
			},
			want: map[string]string{"MessagingServiceSid": "MG1", "To": testTo, "Body": "hi", "StatusCallback": "https://example.com/status", "ApplicationSid": "AP1"},
		},
		{
			name: "MMS",
			send: func(c *Twilio) (*SmsResponse, *Exception, error) {
				return c.SendMMS(testFrom, testTo, "hi", "https://example.com/logo.png", "", "")
			},
			want: map[string]string{"From": testFrom, "To": testTo, "Body": "hi", "MediaUrl": "https://example.com/logo.png"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, form := newTestTwilio(t, "/Messages.json", http.StatusCreated, `{"sid":"SM1","status":"queued"}`)
			response, exception, err := test.send(client)
			if err != nil || exception != nil || response.Sid != "SM1" || response.Status != "queued" {
				t.Fatalf("got %+v, %+v, %v", response, exception, err)
			}
			wantForm(t, *form, test.want)
		})
	}
}

func TestCalls(t *testing.T) {
	const callback = "https://example.com/call"
	for _, test := range []struct {
		name string
		call func(*Twilio) (*VoiceResponse, *Exception, error)
		want map[string]string
	}{
		{
			name: "default callback",
			call: func(c *Twilio) (*VoiceResponse, *Exception, error) {
				return c.CallWithUrlCallbacks(testFrom, testTo, NewCallbackParameters(callback))
			},
			want: map[string]string{"From": testFrom, "To": testTo, "Url": callback, "Timeout": "60", "Record": "false"},
		},
		{
			name: "every callback parameter",
			call: func(c *Twilio) (*VoiceResponse, *Exception, error) {
				return c.CallWithUrlCallbacks(testFrom, testTo, &CallbackParameters{
					Url: callback, Method: "GET", FallbackUrl: "https://example.com/fallback", FallbackMethod: "PUT",
					StatusCallback: "https://example.com/status", StatusCallbackMethod: "POST", SendDigits: "12#", IfMachine: "Hangup", Record: true,
				})
			},
			want: map[string]string{"From": testFrom, "To": testTo, "Url": callback, "Method": "GET", "FallbackUrl": "https://example.com/fallback", "FallbackMethod": "PUT",
				"StatusCallback": "https://example.com/status", "StatusCallbackMethod": "POST", "SendDigits": "12#", "IfMachine": "Hangup", "Record": "true"},
		},
		{
			name: "application",
			call: func(c *Twilio) (*VoiceResponse, *Exception, error) {
				return c.CallWithApplicationCallbacks(testFrom, testTo, "AP1")
			},
			want: map[string]string{"From": testFrom, "To": testTo, "ApplicationSid": "AP1"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, form := newTestTwilio(t, "/Calls.json", http.StatusCreated, `{"sid":"CA1"}`)
			response, exception, err := test.call(client)
			if err != nil || exception != nil || response.Sid != "CA1" {
				t.Fatalf("got %+v, %+v, %v", response, exception, err)
			}
			wantForm(t, *form, test.want)
		})
	}
}

// sends calls both endpoints and reports what each returned.
func sends(client *Twilio) map[string]func() (responded bool, exception *Exception, err error) {
	return map[string]func() (bool, *Exception, error){
		"/Messages.json": func() (bool, *Exception, error) {
			response, exception, err := client.SendSMS(testFrom, testTo, "hi", "", "")
			return response != nil, exception, err
		},
		"/Calls.json": func() (bool, *Exception, error) {
			response, exception, err := client.CallWithApplicationCallbacks(testFrom, testTo, "AP1")
			return response != nil, exception, err
		},
	}
}

func TestTwilioRefusalIsAnException(t *testing.T) {
	for _, path := range []string{"/Messages.json", "/Calls.json"} {
		client, _ := newTestTwilio(t, path, http.StatusBadRequest, `{"status":400,"code":21211,"message":"invalid number"}`)
		responded, exception, err := sends(client)[path]()
		if responded || err != nil || exception == nil || *exception != (Exception{Status: 400, Code: 21211, Message: "invalid number"}) {
			t.Errorf("%s: got %v, %+v, %v", path, responded, exception, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type brokenBody struct{ err error }

func (b brokenBody) Read([]byte) (int, error) { return 0, b.err }
func (brokenBody) Close() error               { return nil }

func TestTransportFailuresAreReturned(t *testing.T) {
	broken := errors.New("broken connection")
	for name, transport := range map[string]roundTrip{
		"request": func(*http.Request) (*http.Response, error) { return nil, broken },
		"body": func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusCreated, Body: brokenBody{broken}}, nil
		},
	} {
		client := NewTwilioClientCustomHTTP(testAccount, testToken, &http.Client{Transport: transport})
		for path, send := range sends(client) {
			if _, exception, err := send(); !errors.Is(err, broken) || exception != nil {
				t.Errorf("%s %s: got %+v, %v", name, path, exception, err)
			}
		}
	}
}

func TestInvalidBaseURL(t *testing.T) {
	client := &Twilio{BaseUrl: "http://bad\x7fhost"}
	if _, _, err := client.SendSMS(testFrom, testTo, "hi", "", ""); err == nil {
		t.Error("an invalid URL was accepted")
	}
}

func TestZeroClientUsesTheDefaultHTTPClient(t *testing.T) {
	client, _ := newTestTwilio(t, "/Messages.json", http.StatusCreated, `{"sid":"SM1"}`)
	client.HTTPClient = nil
	if response, _, err := client.SendSMS(testFrom, testTo, "hi", "", ""); err != nil || response.Sid != "SM1" {
		t.Errorf("got %+v, %v", response, err)
	}
}

func TestDates(t *testing.T) {
	want := time.Date(2010, 8, 16, 3, 45, 1, 0, time.UTC)
	const date = "Mon, 16 Aug 2010 03:45:01 +0000"
	sms := SmsResponse{DateCreated: date, DateUpdate: date, DateSent: date}
	voice := VoiceResponse{DateCreated: date, DateUpdated: date, StartTime: date, EndTime: date}
	for name, parse := range map[string]func() (time.Time, error){
		"sms created": sms.DateCreatedAsTime, "sms updated": sms.DateUpdateAsTime, "sms sent": sms.DateSentAsTime,
		"call created": voice.DateCreatedAsTime, "call updated": voice.DateUpdatedAsTime,
		"call start": voice.StartTimeAsTime, "call end": voice.EndTimeAsTime,
	} {
		if got, err := parse(); err != nil || !got.Equal(want) {
			t.Errorf("%s = %v, %v", name, got, err)
		}
	}
}

func TestCheckRequestSignatureRejectsUnusableRequests(t *testing.T) {
	client := Twilio{AuthToken: testAuthToken}
	if _, err := client.CheckRequestSignature(httptest.NewRequest(http.MethodGet, "/", nil), testServerURL); err == nil {
		t.Error("a GET request was accepted")
	}
	malformed := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("a=%zz"))
	malformed.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := client.CheckRequestSignature(malformed, testServerURL); err == nil {
		t.Error("a malformed form was accepted")
	}
}

func TestGenerateSignature(t *testing.T) {
	client := Twilio{AuthToken: testAuthToken}
	signature, err := client.GenerateSignature(testServerURL+"/1ed898x", url.Values{"b": {"2"}, "a": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/1ed898x", strings.NewReader("a=1&b=2"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("X-Twilio-Signature", string(signature))
	if valid, err := client.CheckRequestSignature(request, testServerURL); err != nil || !valid {
		t.Errorf("own signature: %v, %v", valid, err)
	}
}
