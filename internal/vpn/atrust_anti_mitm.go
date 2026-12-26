package vpn

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/mythologyli/zju-connect/client/atrust/auth"
)

func atrustNonce() (string, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("生成 anti-MITM 随机挑战失败: %w", err)
	}
	return strings.ToUpper(hex.EncodeToString(nonce)), nil
}

func (s *atrustPwdSession) performAntiMITMRequest(ctx context.Context, ticket string) error {
	nonce, err := atrustNonce()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Nonce  string `json:"nonce"`
		Ticket string `json:"ticket"`
	}{
		Nonce:  nonce,
		Ticket: ticket,
	})
	if err != nil {
		return err
	}
	params := auth.WithSharedParams(url.Values{"mobileId": {s.deviceID}})
	path := "/controller/v1/public/antiMITMRequest?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	s.setHeaders(req, "application/json")
	s.signControllerRequest(req, payload)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	body, err := s.readBody(resp, "antiMITMRequest")
	if err != nil {
		return err
	}
	actual, err := hex.DecodeString(strings.TrimSpace(resp.Header.Get("X-Response-Sig")))
	if err != nil || !hmac.Equal(actual, atrustHMACBytes(s.signKey, body)) {
		return errors.New("防中间人校验失败，网关响应签名无效")
	}
	var re struct {
		Code json.Number `json:"code"`
		Data struct {
			Nonce string `json:"nonce"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &re) != nil {
		return errors.New("防中间人校验失败，无法解析网关响应")
	}
	code, err := re.Code.Int64()
	if err != nil {
		return errors.New("防中间人校验失败，网关未返回有效状态码")
	}
	// A signed rejection can omit data.nonce. Report it before checking the echo.
	switch code {
	case 10000004:
		return errors.New("防中间人校验失败，网关未找到会话（错误码 10000004）")
	case 10000008:
		return errors.New("网关拒绝防中间人校验，已中止登录（错误码 10000008）")
	case 0:
		if re.Data.Nonce != nonce {
			return errors.New("防中间人校验失败，网关返回的 nonce 与本次请求不一致")
		}
		return nil
	default:
		return fmt.Errorf("网关拒绝防中间人校验（错误码 %d）", code)
	}
}
