// Package subscription turns explicitly selected inputs into reviewable edits
// of the workspace's single YAML document. It never writes that document.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxInput = 4 << 20
	maxNodes = 10000
	maxName  = 512
)

// Source is private data. Store the entire record (including pasted text,
// URL, authorization, processing instructions and names) in the secret store.
// Use exactly one of URL and Text. Before is a node to insert new items before
// in the document and in matching target groups. The default is append.
type Source struct {
	ID, Name                 string
	URL, Authorization, Text string
	Pipeline                 string
	Groups                   []string
	Before                   string
}

func (s Source) validate() error {
	if !validName(s.Name) || !validName(s.ID) {
		return errors.New("请填写来源名称和标识")
	}
	if (s.URL == "") == (s.Text == "") {
		return errors.New("请选择订阅地址或粘贴内容")
	}
	if len(s.Text) > maxInput || len(s.URL) > 8192 || len(s.Authorization) > 8192 || strings.ContainsAny(s.Authorization, "\r\n") {
		return errors.New("来源内容过长或认证格式无效")
	}
	if s.URL != "" {
		if _, err := sourceURL(s.URL); err != nil {
			return err
		}
	} else if s.Authorization != "" {
		return errors.New("粘贴内容不需要请求认证")
	}
	if len(s.Groups) > 32 || (s.Before != "" && !validName(s.Before)) {
		return errors.New("请检查目标组和插入位置")
	}
	for _, g := range s.Groups {
		if !validName(g) {
			return errors.New("目标组名称无效")
		}
	}
	_, err := compile(s.Pipeline)
	return err
}

func sourceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" && u.Fragment == "" && u.Opaque == "" {
		ip, _ := netip.ParseAddr(u.Hostname())
		if u.Scheme == "https" || (u.Scheme == "http" && ip.IsLoopback()) {
			return u, nil
		}
	}
	return nil, errors.New("请填写有效的 HTTPS 订阅地址")
}

type Usage struct {
	Used, Total int64
	Expires     time.Time
}

func usage(header string) Usage {
	var u Usage
	for _, part := range strings.Split(header, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "upload", "download":
			if n <= math.MaxInt64-u.Used {
				u.Used += n
			}
		case "total":
			u.Total = n
		case "expire":
			if n > 0 && n <= 253402300799 {
				u.Expires = time.Unix(n, 0).UTC()
			}
		}
	}
	return u
}

// readSource never returns a transport error containing the private URL or
// reflects a remote response body into diagnostics.
func readSource(ctx context.Context, s Source, client *http.Client) ([]byte, Usage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Usage{}, err
	}
	if err := s.validate(); err != nil {
		return nil, Usage{}, err
	}
	if s.Text != "" {
		return []byte(s.Text), Usage{}, nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	if c.Timeout <= 0 || c.Timeout > 30*time.Second {
		c.Timeout = 30 * time.Second
	}
	c.Jar = nil
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		origin := via[0].URL
		if len(via) > 3 || origin.Scheme != r.URL.Scheme || !strings.EqualFold(origin.Host, r.URL.Host) {
			return http.ErrUseLastResponse
		}
		r.Header.Del("Referer")
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return nil, Usage{}, errors.New("订阅地址无效")
	}
	req.Header.Set("User-Agent", "Clash.Meta/nelan")
	if s.Authorization != "" {
		req.Header.Set("Authorization", s.Authorization)
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, Usage{}, ctx.Err()
		}
		return nil, Usage{}, errors.New("无法获取订阅，请检查网络、证书或地址")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, Usage{}, fmt.Errorf("订阅请求返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInput+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, Usage{}, ctx.Err()
		}
		return nil, Usage{}, errors.New("订阅响应未读完，请重试")
	}
	if len(data) > maxInput {
		return nil, Usage{}, errors.New("单个订阅不能超过 4 MiB")
	}
	return data, usage(resp.Header.Get("Subscription-Userinfo")), nil
}
