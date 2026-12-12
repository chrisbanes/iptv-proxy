// Package xtreamcodes provides a Golang interface to the Xtream-Codes IPTV Server API.
package xtreamcodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

var defaultUserAgent = "curl/8.7.1"

// No overall Timeout: XMLTV and large stream lists can take minutes to download.
// Dial and ResponseHeaderTimeout catch unreachable or silent servers; callers bound the total via the context.
var defaultHTTPClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	},
}

type StatusCodeError struct {
	StatusCode int
}

func (e *StatusCodeError) Error() string {
	return fmt.Sprintf("status code was %d, expected 2XX-3XX", e.StatusCode)
}

// XtreamClient is the client used to communicate with a Xtream-Codes server.
type XtreamClient struct {
	Username  string
	Password  string
	BaseURL   string
	UserAgent string

	ServerInfo ServerInfo
	UserInfo   UserInfo

	// Our HTTP client to communicate with Xtream
	HTTP    *http.Client
	Context context.Context

	// Stream ID -> stream_type, filled by GetStreams for use with GetStreamURL.
	streamsMu   sync.Mutex
	streamTypes map[int]string
}

// NewClient returns an initialized XtreamClient with the given values.
func NewClient(username, password, baseURL string) (*XtreamClient, error) {
	return newClient(context.Background(), username, password, baseURL, defaultUserAgent)
}

// NewClientWithContext returns an initialized XtreamClient with the given values.
func NewClientWithContext(ctx context.Context, username, password, baseURL string) (*XtreamClient, error) {
	return newClient(ctx, username, password, baseURL, defaultUserAgent)
}

// NewClientWithUserAgent returns an initialized XtreamClient with the given values.
func NewClientWithUserAgent(ctx context.Context, username, password, baseURL, userAgent string) (*XtreamClient, error) {
	return newClient(ctx, username, password, baseURL, userAgent)
}

func newClient(ctx context.Context, username, password, baseURL, userAgent string) (*XtreamClient, error) {
	if _, err := url.Parse(baseURL); err != nil {
		return nil, fmt.Errorf("error parsing url: %w", err)
	}

	client := &XtreamClient{
		Username:  username,
		Password:  password,
		BaseURL:   baseURL,
		UserAgent: userAgent,

		HTTP:    defaultHTTPClient,
		Context: ctx,

		streamTypes: make(map[int]string),
	}

	authData, err := client.sendRequest("", nil)
	if err != nil {
		return nil, fmt.Errorf("error sending authentication request: %w", err)
	}

	a := &AuthenticationResponse{}
	if err := json.Unmarshal(authData, a); err != nil {
		return nil, fmt.Errorf("error unmarshaling json: %w", err)
	}

	client.ServerInfo = a.ServerInfo
	client.UserInfo = a.UserInfo

	return client, nil
}

// GetStreamURL will return a stream URL string for the given streamID and wantedFormat.
// The stream must have been returned by an earlier GetStreams call on this client.
//
// Live:   http(s)://domain:port/live/username/password/streamID.ext (ext from allowed_output_formats)
// VOD:    http(s)://domain:port/movie/username/password/streamID.ext (ext from container_extension)
// Series: http(s)://domain:port/series/username/password/streamID.ext (ext from container_extension)
func (c *XtreamClient) GetStreamURL(streamID int, wantedFormat string) (string, error) {
	c.streamsMu.Lock()
	streamType, ok := c.streamTypes[streamID]
	c.streamsMu.Unlock()
	if !ok {
		return "", fmt.Errorf("%d is not a valid stream id", streamID)
	}

	path := "live" // also covers created_live and radio_streams
	switch streamType {
	case "movie", "series":
		path = streamType
	default:
		if !slices.Contains(c.UserInfo.AllowedOutputFormats, wantedFormat) {
			return "", fmt.Errorf("%s is not an allowed output format", wantedFormat)
		}
	}

	return fmt.Sprintf("%s/%s/%s/%s/%d.%s", c.BaseURL, path, url.PathEscape(c.Username), url.PathEscape(c.Password), streamID, wantedFormat), nil
}

// GetLiveCategories will return a slice of categories for live streams.
func (c *XtreamClient) GetLiveCategories() ([]Category, error) {
	return c.GetCategories("live")
}

// GetVideoOnDemandCategories will return a slice of categories for VOD streams.
func (c *XtreamClient) GetVideoOnDemandCategories() ([]Category, error) {
	return c.GetCategories("vod")
}

// GetSeriesCategories will return a slice of categories for series streams.
func (c *XtreamClient) GetSeriesCategories() ([]Category, error) {
	return c.GetCategories("series")
}

// GetCategories is a helper function used by GetLiveCategories, GetVideoOnDemandCategories and
// GetSeriesCategories to reduce duplicate code.
func (c *XtreamClient) GetCategories(catType string) ([]Category, error) {
	cats := make([]Category, 0)
	if err := c.getJSON(fmt.Sprintf("get_%s_categories", catType), nil, &cats); err != nil {
		return nil, err
	}

	for idx := range cats {
		cats[idx].Type = catType
	}

	return cats, nil
}

// GetLiveStreams will return a slice of live streams.
// You can also optionally provide a categoryID to limit the output to members of that category.
func (c *XtreamClient) GetLiveStreams(categoryID string) ([]Stream, error) {
	return c.GetStreams("live", categoryID)
}

// GetVideoOnDemandStreams will return a slice of VOD streams.
// You can also optionally provide a categoryID to limit the output to members of that category.
func (c *XtreamClient) GetVideoOnDemandStreams(categoryID string) ([]Stream, error) {
	return c.GetStreams("vod", categoryID)
}

// GetStreams is a helper function used by GetLiveStreams and GetVideoOnDemandStreams
// to reduce duplicate code.
func (c *XtreamClient) GetStreams(streamAction, categoryID string) ([]Stream, error) {
	// For whatever reason, unlike live and vod, series streams action doesn't have "_streams".
	if streamAction != "series" {
		streamAction = fmt.Sprintf("%s_streams", streamAction)
	}

	streams := make([]Stream, 0)
	if err := c.getJSON("get_"+streamAction, categoryParams(categoryID), &streams); err != nil {
		return nil, err
	}

	c.streamsMu.Lock()
	for _, stream := range streams {
		c.streamTypes[int(stream.ID)] = stream.Type
	}
	c.streamsMu.Unlock()

	return streams, nil
}

// GetSeries will return a slice of all available Series.
// You can also optionally provide a categoryID to limit the output to members of that category.
func (c *XtreamClient) GetSeries(categoryID string) ([]SeriesInfo, error) {
	seriesInfos := make([]SeriesInfo, 0)
	if err := c.getJSON("get_series", categoryParams(categoryID), &seriesInfos); err != nil {
		return nil, err
	}
	return seriesInfos, nil
}

// GetSeriesInfo will return a series info for the given seriesID.
func (c *XtreamClient) GetSeriesInfo(seriesID string) (*Series, error) {
	if seriesID == "" {
		return nil, fmt.Errorf("series ID can not be empty")
	}

	seriesInfo := &Series{}
	if err := c.getJSON("get_series_info", url.Values{"series_id": {seriesID}}, seriesInfo); err != nil {
		return nil, err
	}
	return seriesInfo, nil
}

// GetVideoOnDemandInfo will return VOD info for the given vodID.
func (c *XtreamClient) GetVideoOnDemandInfo(vodID string) (*VideoOnDemandInfo, error) {
	if vodID == "" {
		return nil, fmt.Errorf("vod ID can not be empty")
	}

	vodInfo := &VideoOnDemandInfo{}
	if err := c.getJSON("get_vod_info", url.Values{"vod_id": {vodID}}, vodInfo); err != nil {
		return nil, err
	}
	return vodInfo, nil
}

// GetShortEPG returns a short version of the EPG for the given streamID. If no limit is provided, the next 4 items in the EPG will be returned.
func (c *XtreamClient) GetShortEPG(streamID string, limit int) ([]EPGInfo, error) {
	return c.getEPG("get_short_epg", streamID, limit)
}

// GetEPG returns the full EPG for the given streamID.
func (c *XtreamClient) GetEPG(streamID string) ([]EPGInfo, error) {
	return c.getEPG("get_simple_data_table", streamID, 0)
}

// GetXMLTV will return a slice of bytes for the XMLTV EPG file available from the provider.
func (c *XtreamClient) GetXMLTV() ([]byte, error) {
	return c.sendRequest("xmltv.php", nil)
}

func (c *XtreamClient) getEPG(action, streamID string, limit int) ([]EPGInfo, error) {
	if streamID == "" {
		return nil, fmt.Errorf("stream ID can not be empty")
	}

	params := url.Values{"stream_id": {streamID}}
	if limit > 0 {
		params.Add("limit", strconv.Itoa(limit))
	}

	var epg epgContainer
	if err := c.getJSON(action, params, &epg); err != nil {
		return nil, err
	}
	return epg.EPGListings, nil
}

func categoryParams(categoryID string) url.Values {
	if categoryID == "" {
		return nil
	}
	return url.Values{"category_id": {categoryID}}
}

func (c *XtreamClient) getJSON(action string, parameters url.Values, v any) error {
	data, err := c.sendRequest(action, parameters)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (c *XtreamClient) sendRequest(action string, parameters url.Values) ([]byte, error) {
	file := "player_api.php"
	if action == "xmltv.php" {
		file, action = action, ""
	}

	query := url.Values{"username": {c.Username}, "password": {c.Password}}
	if action != "" {
		query.Set("action", action)
	}
	for k, v := range parameters {
		query[k] = v
	}

	request, err := http.NewRequestWithContext(c.Context, http.MethodGet, fmt.Sprintf("%s/%s?%s", c.BaseURL, file, query.Encode()), nil)
	if err != nil {
		return nil, fmt.Errorf("cannot build request: %w", stripURL(err))
	}
	request.Header.Set("User-Agent", c.UserAgent)

	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, fmt.Errorf("cannot reach server: %w", stripURL(err))
	}
	defer response.Body.Close()

	if response.StatusCode > 399 {
		return nil, &StatusCodeError{StatusCode: response.StatusCode}
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("cannot read response: %w", err)
	}
	return body, nil
}

// stripURL drops the request URL, which contains the password, from a *url.Error.
func stripURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
