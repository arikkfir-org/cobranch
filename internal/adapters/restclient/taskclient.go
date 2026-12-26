package restclient

import "net/http"

// taskTransport sends each request as a task's token through a retrier.
type taskTransport struct {
	token  taskToken
	sender *retrier
}

// TaskClient returns a client for Cobranch's other servers that sends its requests as the REST API's do: as the token in
// tokenFile, through client, retrying what a retry may get past (Once).
func TaskClient(tokenFile string, client *http.Client) *http.Client {
	return &http.Client{Transport: taskTransport{token: taskToken(tokenFile), sender: retrying(client)}}
}

// RoundTrip sends req (http.RoundTripper).
func (t taskTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	req = req.Clone(ctx)
	if err := t.token.authorize(ctx, req); err != nil {
		return nil, err
	}
	return t.sender.Do(req)
}
