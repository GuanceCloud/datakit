// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package endpoint implements HTTP request on datakit output.
package endpoint

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/avast/retry-go"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpcli"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	dnet "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/net"
)

var (
	l = logger.DefaultSLogger("endpoint")

	DefaultRetryCount = 1
	DefaultRetryDelay = time.Second
)

type EndPoint struct {
	owner,
	scheme,
	RawURL,
	Token,
	Host,
	Hostname string

	HTTPHeaders,
	CategoryURL map[string]string

	httpCli  atomic.Pointer[http.Client]
	edgeflow *edgeFlowRouter

	// optionals
	proxy string
	apis  []string

	maxHTTPIdleConnectionPerHost int
	maxHTTPConnections           int
	maxRetryCount                int

	httpTimeout,
	mockedDelay,
	httpIdleTimeout,
	retryDelay time.Duration

	nullTransport,
	insecureSkipVerify,
	disablePkgID,
	httpTrace bool

	dnsDialOpts dnet.DNSCacheDialOptions

	uploadRetryAt atomic.Int64
	uploadLogAt   atomic.Int64
}

func (ep *EndPoint) String() string {
	return fmt.Sprintf("[host: %s][token: %s][apis: %s]",
		ep.Host, ep.Token, strings.Join(ep.apis, ","))
}

type endPointOption func(*EndPoint)

func DisablePackageID(on bool) endPointOption {
	return func(ep *EndPoint) {
		ep.disablePkgID = on
	}
}

func WithOwner(x string) endPointOption {
	return func(ep *EndPoint) {
		ep.owner = x
	}
}

func WithAPIs(arr []string) endPointOption {
	return func(ep *EndPoint) {
		ep.apis = arr
	}
}

func WithHTTPTrace(on bool) endPointOption {
	return func(ep *EndPoint) {
		ep.httpTrace = on
	}
}

func WithDNSDialOptions(opts dnet.DNSCacheDialOptions) endPointOption {
	return func(ep *EndPoint) {
		ep.dnsDialOpts = opts
	}
}

func WithInsecureSkipVerify(on bool) endPointOption {
	return func(ep *EndPoint) {
		ep.insecureSkipVerify = on
	}
}

func WithMaxHTTPIdleConnectionPerHost(n int) endPointOption {
	return func(ep *EndPoint) {
		if n > 0 {
			ep.maxHTTPIdleConnectionPerHost = n
		}
	}
}

func WithMaxHTTPConnections(n int) endPointOption {
	return func(ep *EndPoint) {
		if n > 0 {
			ep.maxHTTPConnections = n
		}
	}
}

func WithHTTPIdleTimeout(du time.Duration) endPointOption {
	return func(ep *EndPoint) {
		if du > 0 {
			ep.httpIdleTimeout = du
		}
	}
}

func WithHTTPTimeout(timeout time.Duration) endPointOption {
	return func(ep *EndPoint) {
		if timeout > time.Duration(0) {
			ep.httpTimeout = timeout
		}
	}
}

func WithMaxRetryCount(count int) endPointOption {
	return func(ep *EndPoint) {
		if count > 0 {
			if count > 10 {
				count = 10
			}
			ep.maxRetryCount = count
		}
	}
}

func WithRetryDelay(delay time.Duration) endPointOption {
	return func(ep *EndPoint) {
		if delay >= 0 {
			ep.retryDelay = delay
		}
	}
}

func WithProxy(proxy string) endPointOption {
	return func(ep *EndPoint) {
		ep.proxy = proxy
	}
}

func WithHTTPHeaders(headers map[string]string) endPointOption {
	return func(ep *EndPoint) {
		for k, v := range headers {
			if len(v) > 0 { // ignore empty header value
				ep.HTTPHeaders[k] = v
			} else {
				l.Warnf("ignore empty value on header %q", k)
			}
		}
	}
}

func NewEndpoint(urlstr string, opts ...endPointOption) (*EndPoint, error) {
	u, err := url.ParseRequestURI(urlstr)
	if err != nil {
		// net/url includes the original, potentially credential-bearing URL in its error.
		return nil, errors.New("invalid endpoint URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("endpoint URL must use http or https")
	}

	ep := &EndPoint{
		RawURL:      urlstr,
		CategoryURL: map[string]string{},
		HTTPHeaders: map[string]string{},
		Token:       u.Query().Get("token"),
		Host:        u.Host,
		Hostname:    u.Hostname(),
		scheme:      u.Scheme,
		owner:       "NOT-SET",
		dnsDialOpts: dnet.DNSCacheDialOptions{
			IPFamilyPolicy: dnet.IPFamilyPolicyAuto,
		},
	}

	// setup options on enpoint URL string.
	if x := u.Query().Get("mocked-delay"); x != "" {
		if du, err := time.ParseDuration(x); err == nil {
			l.Infof("set mocked-delay to %s", du)
			ep.mockedDelay = du
		} else {
			l.Warnf("invalid arg value for mocked-delay=%s: %s, expect duration string, ignored", x, err)
		}
	}

	if x := u.Query().Get("null-transport"); x != "" {
		if b, err := strconv.ParseBool(x); err == nil {
			l.Info("set null-transport on")
			ep.nullTransport = b
		} else {
			l.Warnf("invalid arg value for null-transport=%s: %s, "+
				"expect boolean string(1, t, T, TRUE, true, True, 0, f, F, FALSE, false, False), ignored",
				x, err)
		}
	}

	// apply options
	for _, opt := range opts {
		if opt != nil {
			opt(ep)
		}
	}

	for _, api := range ep.apis {
		if q := u.Query().Encode(); q != "" {
			ep.CategoryURL[api] = fmt.Sprintf("%s://%s%s?%s",
				ep.scheme,
				ep.Host,
				api,
				q)
		} else {
			ep.CategoryURL[api] = fmt.Sprintf("%s://%s%s",
				ep.scheme,
				ep.Host,
				api)
		}
	}

	if err := ep.SetupHTTP(); err != nil {
		return nil, err
	}

	if ep.edgeflow != nil {
		seed := *u
		seed.Path, seed.RawPath = topologyPath, ""
		go ep.edgeflow.run(seed.String(), ep.SendReqNoRedirect, datakit.Exit.Wait())
	}
	return ep, nil
}

func (ep *EndPoint) getHTTPCliOpts() *httpcli.Options {
	dnsDialOpts := ep.dnsDialOpts
	if dnsDialOpts.IPFamilyPolicy == "" {
		dnsDialOpts.IPFamilyPolicy = dnet.IPFamilyPolicyAuto
	}
	dnsDialOpts.Freq = defaultDNSCacheFreq
	dnsDialOpts.LookupTimeout = defaultDNSCacheLookUpTimeout
	dialContext, err := dnet.GetDNSCacheDialContext(dnsDialOpts)
	if err != nil {
		l.Warnf("GetDNSCacheDialContext failed: %v", err)
		dialContext = nil // if failed, then not use dns cache.
	}

	cliOpts := &httpcli.Options{
		DialTimeout:         ep.httpTimeout, // NOTE: should not use http timeout as dial timeout.
		MaxIdleConns:        ep.maxHTTPConnections,
		MaxIdleConnsPerHost: ep.maxHTTPIdleConnectionPerHost,
		IdleConnTimeout:     ep.httpIdleTimeout,
		NullTransport:       ep.nullTransport,
		MockedDelay:         ep.mockedDelay,
		DialContext:         dialContext,
		Logger:              l,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: ep.insecureSkipVerify, // nolint: gosec
		},
	}

	if ep.proxy != "" { // set proxy
		if u, err := url.ParseRequestURI(ep.proxy); err != nil {
			l.Warnf("parse http proxy %q failed err: %s, ignored and no proxy set", ep.proxy, err.Error())
		} else {
			if ProxyURLOK(u) {
				cliOpts.ProxyURL = u
				l.Infof("set proxy to %q ok", ep.proxy)
			} else {
				l.Warnf("invalid proxy URL: %s, ignored", u)
			}
		}
	}

	return cliOpts
}

func ProxyURLOK(u *url.URL) bool {
	return u.Scheme == "https" || u.Scheme == "http"
}

func (ep *EndPoint) SetupHTTP() error {
	client := httpcli.Cli(ep.getHTTPCliOpts())
	client.Timeout = ep.httpTimeout
	ep.httpCli.Store(client)

	// Do not override exit valid setting, but protect retry with valid default settings.
	if ep.maxRetryCount <= 0 {
		ep.maxRetryCount = DefaultRetryCount
	}

	return nil
}

func (ep *EndPoint) Transport() *http.Transport {
	return httpcli.Transport(ep.getHTTPCliOpts())
}

func (ep *EndPoint) CloseIdleConnections() {
	if client := ep.httpCli.Load(); client != nil {
		client.CloseIdleConnections()
	}
}

type AggrData struct {
	Context context.Context

	API,
	Category,
	ContentType,
	ContentEncoding string

	Body    []byte
	RawLen  int
	Points  int
	Headers map[string]string
}

type writePayloadRequest struct {
	context context.Context

	api,
	dynamicURL,
	category,
	contentType,
	contentEncoding,
	sentEncodingLabel string

	body        []byte
	rawLen      int
	points      int
	httpHeaders map[string]string

	cacheClean,
	shutdownDrain,
	addPackageID,
	addPointsHeader,
	recordPointMetrics bool

	cacheBody *compact.Body
}

func (ep *EndPoint) writePoints(w *compact.Writer) error {
	compact.WithBodyCallback(ep.WritePointData)(w)
	return w.BuildPointsBody()
}

func (ep *EndPoint) WritePointData(w *compact.Writer, b *compact.Body) error {
	cat := b.Cat().String()
	if b.Cat() == point.DynamicDWCategory {
		// NOTE: datakit category deprecated, we use point category
		cat = point.DynamicDWCategory.String()
	}

	requrl, resp, body, err := ep.sendPayload(&writePayloadRequest{
		context:            w.Context,
		shutdownDrain:      w.NoWAL && w.Context != nil,
		api:                b.Cat().URL(),
		dynamicURL:         w.DynamicURL,
		category:           cat,
		contentType:        b.Enc().HTTPContentType(),
		contentEncoding:    w.Compression.HTTPContentEncoding(),
		sentEncodingLabel:  payloadMetricEncodingLabel(w.Compression.HTTPContentEncoding()),
		body:               b.Buf(),
		rawLen:             int(b.RawLen()),
		points:             int(b.Npts()),
		httpHeaders:        w.HTTPHeaders,
		cacheClean:         w.CacheClean,
		addPackageID:       true,
		addPointsHeader:    true,
		recordPointMetrics: true,
		cacheBody:          b,
	})
	if b.Cat() == point.SecurityLogging {
		result := "accepted"
		if err != nil {
			result = "failed"
		}
		securityLogUploadPoints.WithLabelValues(result).Add(float64(b.Npts()))
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusForbidden && bytes.Contains(body, []byte("beyondDataUsage")) {
			atomic.StoreInt64(&metrics.BeyondUsage, time.Now().Unix())
		}
		return err
	}
	// Only a validated response can clear the server's usage warning.
	if strings.Contains(requrl, "/v1/write/") && atomic.LoadInt64(&metrics.BeyondUsage) > 0 {
		atomic.StoreInt64(&metrics.BeyondUsage, 0)
	}
	return nil
}

func (ep *EndPoint) WriteAggrData(data *AggrData) (*http.Response, []byte, error) {
	if data == nil {
		return nil, nil, fmt.Errorf("aggr data is nil")
	}

	_, resp, body, err := ep.sendPayload(&writePayloadRequest{
		context:            data.Context,
		api:                data.API,
		category:           data.Category,
		contentType:        data.ContentType,
		contentEncoding:    data.ContentEncoding,
		sentEncodingLabel:  payloadMetricEncodingLabel(data.ContentEncoding),
		body:               data.Body,
		rawLen:             data.RawLen,
		points:             data.Points,
		httpHeaders:        data.Headers,
		addPackageID:       true,
		recordPointMetrics: true,
	})
	return resp, body, err
}

func payloadMetricEncodingLabel(contentEncoding string) string {
	if contentEncoding == "" {
		return "identity"
	}
	return contentEncoding
}

func (ep *EndPoint) resolveRequestURL(api, dynamicURL string) (string, error) {
	requrl, ok := ep.CategoryURL[api]
	if ok {
		return requrl, nil
	}

	if dynamicURL == "" {
		return "", fmt.Errorf("missing upload URL")
	}

	if _, err := url.ParseRequestURI(dynamicURL); err != nil {
		return "", fmt.Errorf("invalid upload URL")
	}

	return dynamicURL, nil
}

func (ep *EndPoint) observePayloadMetrics(p *writePayloadRequest, httpCodeStr string) {
	if p == nil || p.cacheClean {
		if p != nil && p.cacheClean {
			l.Debug("on cache clean, no metric applied")
		}
		return
	}
	if !p.recordPointMetrics {
		return
	}

	cat := p.category
	if cat == "" {
		cat = "unknown"
	}

	rawLen := p.rawLen
	if rawLen <= 0 {
		rawLen = len(p.body)
	}

	sentLabel := p.sentEncodingLabel
	if sentLabel == "" {
		sentLabel = payloadMetricEncodingLabel(p.contentEncoding)
	}

	bytesCounterVec.WithLabelValues(cat, sentLabel, ep.owner, "total").Add(float64(len(p.body)))
	bytesCounterVec.WithLabelValues(cat, sentLabel, ep.owner, httpCodeStr).Add(float64(len(p.body)))
	bytesCounterVec.WithLabelValues(cat, "raw", ep.owner, "total").Add(float64(rawLen))
	bytesCounterVec.WithLabelValues(cat, "raw", ep.owner, httpCodeStr).Add(float64(rawLen))

	if p.points > 0 {
		ptsCounterVec.WithLabelValues(cat, ep.owner, "total").Add(float64(p.points))
		ptsCounterVec.WithLabelValues(cat, ep.owner, httpCodeStr).Add(float64(p.points))
	}
}

func (ep *EndPoint) sendPayload(p *writePayloadRequest) (requrl string, resp *http.Response, body []byte, err error) {
	httpCodeStr := "unknown"
	requrl, err = ep.resolveRequestURL(p.api, p.dynamicURL)
	if err != nil {
		return "", nil, nil, err
	}

	defer func() {
		ep.observePayloadMetrics(p, httpCodeStr)
	}()

	ctx := p.context
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, requrl, bytes.NewBuffer(p.body))
	if err != nil {
		return requrl, nil, nil, ErrDirtyUpload
	}

	if p.addPointsHeader && p.points > 0 {
		req.Header.Set("X-Points", fmt.Sprintf("%d", p.points))
	}
	req.Header.Set("Content-Length", fmt.Sprintf("%d", len(p.body)))
	req.Header.Set("Content-Type", p.contentType)
	if p.contentEncoding != "" {
		req.Header.Set("Content-Encoding", p.contentEncoding)
	}

	if p.addPackageID && !ep.disablePkgID {
		pkgID := ""
		if p.cacheBody != nil {
			for _, h := range p.cacheBody.GetHeaders() {
				if strings.EqualFold(h.Key, "X-Pkg-Id") {
					pkgID = h.Value
					break
				}
			}
		}
		if pkgID == "" {
			pkgID = cliutils.XID("dk_")
		}
		req.Header.Set("X-Pkg-Id", pkgID)
	}

	for k, v := range ep.HTTPHeaders {
		req.Header.Set(k, v)
	}

	for k, v := range p.httpHeaders {
		req.Header.Set(k, v)
	}

	// Persist the sent ID in existing cache headers, including on transport failures.
	if id := req.Header.Get("X-Pkg-Id"); id != "" && p.cacheBody != nil {
		found := false
		for _, h := range p.cacheBody.GetHeaders() {
			if strings.EqualFold(h.Key, "X-Pkg-Id") {
				h.Value = id
				found = true
				break
			}
		}
		if !found {
			p.cacheBody.Headers = append(p.cacheBody.Headers, &compact.HTTPHeader{Key: "X-Pkg-Id", Value: id})
		}
	}
	resp, body, err = ep.sendUpload(req, p)
	if resp != nil {
		httpCodeStr = http.StatusText(resp.StatusCode)
	}
	return requrl, resp, body, err
}

func (ep *EndPoint) GetCategoryURL() map[string]string {
	return ep.CategoryURL
}

func (ep *EndPoint) DatakitPull(args string) ([]byte, error) {
	url, ok := ep.CategoryURL[datakit.DatakitPull]
	if !ok {
		return nil, fmt.Errorf("datakit pull API missing, should not been here")
	}

	req, err := http.NewRequest(http.MethodGet, url+"&"+args, nil)
	if err != nil {
		return nil, err
	}

	// Common HTTP headers appended, such as User-Agent, X-Global-Tags
	for k, v := range ep.HTTPHeaders {
		req.Header.Set(k, v)
	}

	resp, err := ep.SendReq(req)
	if err != nil {
		l.Errorf("datakitPull: %s", err.Error())

		return nil, err
	}

	if resp == nil {
		return nil, ErrRequestTerminated
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		l.Error(err.Error())
		return nil, err
	}

	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("datakitPull failed with status code %d, body: %s", resp.StatusCode, string(body))
	}

	return body, nil
}

// The token check API carries its credential in the path instead of the query.
func requestAPIPath(path string) string {
	if strings.HasPrefix(path, datakit.TokenCheck) {
		return datakit.TokenCheck
	}
	return path
}

func (ep *EndPoint) SendReq(req *http.Request) (resp *http.Response, err error) {
	status := "unknown"
	apiPath := requestAPIPath(req.URL.Path)
	var dirtyErr error

	// Generally, the req.GetBody in DK should not be nil, while we do this to avoid accidents.
	if ep.maxRetryCount > 1 && req.GetBody == nil && req.Body != nil {
		l.Debugf("setup GetBody() on %q", apiPath)

		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("unable to read body: %w", err)
		}

		if len(b) > 0 {
			req.Body = io.NopCloser(bytes.NewReader(b))
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(b)), nil
			}
		}
	}

	delay := ep.retryDelay

	// We must set retry > 0, or the request will fail immediately.
	maxRetry := ep.maxRetryCount
	if maxRetry <= 0 {
		maxRetry = DefaultRetryCount
	}

	l.Debugf("retry %q with delay %s on %d retrying", apiPath, delay, maxRetry)

	if err := retry.Do(
		func() error {
			defer func() {
				if err == nil {
					return
				}

				if req.GetBody == nil {
					l.Debugf("GetBody() not set for request %q, ignored", apiPath)
					return
				}

				if body, ierr := req.GetBody(); ierr == nil {
					req.Body = body // reset body reader, then we can send the request again.
				} else {
					l.Errorf("GetBody() on %q failed: %T", apiPath, ierr)
				}
			}()

			if resp, err = ep.doSendReq(req, false); err != nil {
				status = "unknown"
				if isDirtyUploadError(err) {
					dirtyErr = ErrDirtyUpload
					return retry.Unrecoverable(dirtyErr)
				}

				return err
			}

			if resp.StatusCode/100 == 5 { // server-side error
				status = http.StatusText(resp.StatusCode)
				// Terminate retry on global exit.
				select {
				case <-datakit.Exit.Wait():
					l.Info("retry abort on global exit")
					return nil

				default: // pass
				}
				err = fmt.Errorf("doSendReq: HTTP %d", resp.StatusCode)
				return err
			}

			return nil
		},

		retry.Attempts(uint(maxRetry)),
		retry.Delay(delay),
		retry.Context(req.Context()),

		retry.OnRetry(func(n uint, err error) {
			switch {
			// most of the error is Client.Timeout
			case strings.Contains(err.Error(), "Timeout"):
				status = "timeout"
			default: // Pass
			}

			l.Warnf("request attempt %d for %q failed: status=%s error_type=%T", n+1, apiPath, status, err)
			httpRetry.WithLabelValues(apiPath, ep.owner, status).Inc()
		}),
	); err != nil {
		l.Errorf("request to %q failed: status=%s error_type=%T", apiPath, status, err)

		switch {
		case dirtyErr != nil:
			return resp, dirtyErr
		case errors.As(err, new(retry.Error)):
			return resp, fmt.Errorf("all-retry-failed")
		default:
			return resp, fmt.Errorf("retry request err: %w", err)
		}
	}

	return resp, err
}

// SendReqNoRedirect sends one request using the configured client without
// following redirects. Credentials in the target URL must not reach another host.
func (ep *EndPoint) SendReqNoRedirect(req *http.Request) (*http.Response, error) {
	current := ep.httpCli.Load()
	if current == nil {
		return nil, fmt.Errorf("endpoint HTTP client is not initialized")
	}
	client := *current
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client.Do(req)
}

func (ep *EndPoint) doSendReq(req *http.Request, upload bool) (*http.Response, error) {
	var (
		start       = time.Now()
		httpCodeStr = "unknown"
	)

	urlPath := requestAPIPath(req.URL.Path)
	defer func() {
		apiSumVec.WithLabelValues(urlPath, ep.owner, httpCodeStr).Observe(time.Since(start).Seconds())
	}()

	if ep.httpTrace {
		// s := httpcli.NewHTTPClientTraceStat("dataway", "")
		s := httpcli.GetTracer("dataway", "", urlPath)

		defer s.Metrics()

		req = req.WithContext(httptrace.WithClientTrace(req.Context(), s.Trace()))
	}

	var (
		resp *http.Response
		err  error
	)

	if httpFailRatio > 0 && (time.Since(httpFailStart) < httpFailDuration || int64(httpFailDuration) == 0) {
		if start.Unix()%100 < int64(httpFailRatio) {
			resp = httpMockedFailResp
			goto end
		}
	}

	if upload {
		resp, err = ep.SendReqNoRedirect(req)
	} else if ep.edgeflow != nil && urlPath == datakit.DatakitPull && req.URL.Host == ep.Host && req.URL.Scheme == ep.scheme {
		resp, err = ep.SendReqNoRedirect(req)
		ep.edgeflow.observe(resp)
	} else {
		resp, err = ep.httpCli.Load().Do(req)
	}
	if err != nil {
		// To check if the error is a timeout.
		if ue, ok := err.(*url.Error); ok { // nolint: errorlint
			switch {
			case ue.Timeout():
				httpCodeStr = "timeout"
			case strings.Contains(ue.Error(), "reset by peer"):
				httpCodeStr = "reset-by-pear"
			case strings.Contains(ue.Error(), "connection refused"):
				httpCodeStr = "connection-refused"
			case strings.Contains(ue.Error(), "network is unreachable"):
				httpCodeStr = "network-is-unreachable"
			default:
				httpCodeStr = "unwrapped-url-error"
			}
		}

		return nil, err
	}

end:
	if resp != nil {
		httpCodeStr = http.StatusText(resp.StatusCode)
	}

	return resp, nil
}

func Setup() {
	l = logger.SLogger("endpoint")
}
