package vpn

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
	"github.com/mythologyli/zju-connect/client/authchallenge"
)

const atrustMaxAuthSteps = 8

type atrustAuthServiceInfo struct {
	AuthID   string `json:"authId"`
	AuthType string `json:"authType"`
	SubType  string `json:"subType"`
}

type atrustSMSMode uint8

const (
	atrustSMSModeUnknown atrustSMSMode = iota
	atrustSMSWithoutAuthID
	atrustSMSWithAuthID
)

type atrustAuthStep struct {
	Service        string
	AuthID         string
	SMSMode        atrustSMSMode
	PasswordChange *atrustModifyPwdData
}

func atrustStepFromData(data atrustModifyPwdData) atrustAuthStep {
	step := atrustAuthStep{Service: strings.TrimSpace(data.NextService)}
	if step.Service == "" && len(data.NextServiceList) > 0 {
		step.Service = strings.TrimSpace(data.NextServiceList[0].AuthType)
	}
	if step.Service == "auth/modifyPwd" {
		step.PasswordChange = &data
		return step
	}
	if step.Service == "auth/token" {
		return atrustTokenStep(data.NextServiceList)
	}
	if len(data.NextServiceList) > 0 {
		step.AuthID = data.NextServiceList[0].AuthID
		for _, service := range data.NextServiceList {
			if service.AuthType == step.Service {
				step.AuthID = service.AuthID
				break
			}
		}
	}
	if step.Service == "auth/sendSms" {
		step.Service = "auth/sms"
	}
	if step.Service == "" && step.AuthID != "" {
		step.Service = "auth/sms"
	}
	if step.Service == "auth/sms" {
		if step.AuthID == "" {
			step.SMSMode = atrustSMSWithoutAuthID
		} else {
			step.SMSMode = atrustSMSWithAuthID
		}
	}
	return step
}

func atrustTokenStep(services []atrustAuthServiceInfo) atrustAuthStep {
	// A bare auth/token can be a TOTP challenge. Never guess when the
	// gateway explicitly names an unsupported method.
	if len(services) == 0 {
		return atrustAuthStep{Service: "auth/totp"}
	}
	fallback := atrustAuthStep{Service: "auth/token"}
	for _, service := range services {
		kind := strings.ToLower(strings.TrimSpace(service.AuthType))
		if kind == "auth/token" || kind == "" {
			kind = strings.ToLower(strings.TrimSpace(service.SubType))
		}
		kind = strings.TrimPrefix(kind, "auth/")
		switch kind {
		case "totp", "radius", "challenge":
			return atrustAuthStep{Service: "auth/" + kind, AuthID: service.AuthID}
		case "", "default":
			// A more specific entry may follow the generic one.
			fallback = atrustAuthStep{Service: "auth/totp", AuthID: service.AuthID}
		}
	}
	return fallback
}

type atrustLoginResult struct {
	ClientData   auth.ClientAuthData
	ResourceData []byte
	Username     string
	SID          string
	// SignKey is the hex key from the most recent complete signing challenge.
	SignKey string
}

// zju-connect replaces an empty SignKey with a random one. Nodes that
// verify tunnel signatures reject that key along with the SID.
func (r *atrustLoginResult) sessionOptions() atrust.SessionOptions {
	return atrust.SessionOptions{
		Username:     r.Username,
		SID:          r.SID,
		DeviceID:     r.ClientData.DeviceID,
		MACAddresses: r.ClientData.MACAddresses,
		SignKey:      r.SignKey,
	}
}

func authenticateATrust(
	ctx context.Context,
	gateway *url.URL,
	authHost string,
	settings Settings,
	dial func(context.Context, string, string) (net.Conn, error),
	ask func(context.Context, Challenge) (Answer, error),
) (*atrustLoginResult, error) {
	var data auth.ClientAuthData
	if len(settings.Resume) > 0 {
		if err := json.Unmarshal(settings.Resume, &data); err != nil {
			return nil, err
		}
	}
	handler := newChallengeHandler(ctx, gateway, settings.shouldAutoCaptureBrowser(), ask)
	for retry := false; ; retry = true {
		sess := newATrustLoginSession(authHost, data, dial, ask, handler)
		defer sess.httpClient.CloseIdleConnections()
		sess.serverVersionInfo = data.ServerVersionInfo
		if settings.Save != nil && (data.DeviceID == "" || len(data.MACAddresses) == 0) {
			// A pending approval is tied to this device. Keep its identity
			// across retries without persisting any partially authenticated
			// cookies or reviving a SID from the previous login.
			sess.saveBindingIdentity = func() error {
				identity := auth.ClientAuthData{
					DeviceID: sess.deviceID, MACAddresses: sess.macAddresses,
					ServerVersionInfo: data.ServerVersionInfo,
				}
				for _, cookie := range data.Cookies {
					if cookie.Name != "sid" {
						identity.Cookies = append(identity.Cookies, cookie)
					}
				}
				raw, err := json.Marshal(identity)
				if err != nil || settings.Save(raw) != nil {
					return errors.New("无法保存申请绑定的设备信息，请检查系统凭据库")
				}
				return nil
			}
		}

		policy, err := sess.loginSteps(ctx, settings)
		if err != nil {
			return nil, err
		}
		if policy == nil {
			username, err := sess.onlineInfo(ctx)
			if err != nil {
				return nil, err
			}
			result, err := sess.finishLogin(ctx, username)
			if err != nil || normalizeSPACode(settings.SPA) == "" {
				return result, err
			}
			manifest, err := sess.spaManifest(ctx)
			if err != nil {
				return nil, err
			}
			result.ClientData.ServerVersionInfo = manifest
			return result, nil
		}
		if retry || settings.Method != "auth/psw" {
			return nil, errors.New("网关仍要求修改密码，请前往网关门户处理")
		}
		// The policy and any completed secondary verification belong to
		// this session. Do not replay the old password to rediscover them.
		answer, err := sess.completeForcedPasswordChange(ctx, settings, *policy)
		if err != nil {
			return nil, err
		}
		if !answer.SkipPasswordChange {
			settings.Password = answer.NewPassword
			renamed := answer.NewUsername != "" && answer.NewUsername != settings.Username
			if renamed {
				settings.Username = answer.NewUsername
			}
			if renamed && settings.OnAccountRenamed != nil {
				if err := settings.OnAccountRenamed(settings.Username, settings.Password); err != nil {
					return nil, err
				}
			} else if settings.OnPasswordChanged != nil {
				settings.OnPasswordChanged(settings.Password)
			}
		}
		// Retry once with the same device and trust cookies, without a SID.
		data, _ = sess.clientAuthData(false)
	}
}

func (sess *atrustPwdSession) loginSteps(ctx context.Context, settings Settings) (*atrustModifyPwdData, error) {
	_, savedSID := sess.clientAuthData(true)
	config, err := sess.authConfig(ctx)
	if savedSID != "" && expiredAuthConfig(err) {
		if settings.ResumeOnly {
			return nil, ErrSessionExpired
		}
		// Only repeat the public GET. No password, SMS, or other interactive
		// step has been sent. A gateway denial must not restart a login.
		sess.discardSavedSID(savedSID)
		config, err = sess.authConfig(ctx)
	}
	if err != nil {
		return nil, err
	}
	if config.IsLogin != nil && *config.IsLogin == 1 {
		return nil, nil
	}
	if settings.ResumeOnly {
		return nil, ErrSessionExpired
	}
	sess.discardSavedSID(savedSID)

	method := strings.TrimSpace(settings.Method)
	source, ok := config.gatewayAuth().Choose(method, settings.Domain)
	if !ok {
		return nil, fmt.Errorf("auth type/login domain combination not found: auth type: %s, login domain: %s", method, settings.Domain)
	}
	domain := source.LoginDomain

	var step atrustAuthStep
	switch method {
	case "auth/psw":
		if strings.TrimSpace(settings.Username) == "" {
			return nil, errors.New("请输入账号")
		}
		if settings.Password == "" {
			return nil, errors.New("请输入密码")
		}
		data, err := sess.loginPassword(ctx, settings.Username, settings.Password, domain)
		if err != nil {
			return nil, err
		}
		step = atrustStepFromData(data)
	case "auth/smsCheckCode":
		phone := strings.TrimSpace(settings.Phone)
		if phone == "" {
			return nil, errors.New("请输入手机号")
		}
		if err := sess.loginPrimarySMS(ctx, phone, domain); err != nil {
			return nil, err
		}
	case "auth/cas":
		if err := sess.loginCAS(ctx, source.loginURL, domain); err != nil {
			return nil, err
		}
	case "auth/httpsOauth2":
		if err := sess.loginHTTPSOAuth2(ctx, source.loginURL, domain); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported auth type: %s", method)
	}

	if err := sess.reportEnv(ctx); err != nil {
		return nil, err
	}
	return sess.continueAuth(ctx, step)
}

func expiredAuthConfig(err error) bool {
	var status *atrustHTTPError
	if errors.As(err, &status) {
		return status.operation == "authConfig" && (status.status == http.StatusUnauthorized || status.status == http.StatusForbidden)
	}
	var rejected *atrustConfigRejection
	return errors.As(err, &rejected) && (rejected.code == 10000004 || rejected.code == 75500002)
}

func (s *atrustPwdSession) discardSavedSID(saved string) {
	if saved == "" {
		return
	}
	_, current := s.clientAuthData(true)
	if current == saved {
		// Restore always installs the persisted cookie at "/" on baseHost.
		// Keep trust cookies and any replacement issued by authConfig.
		u := &url.URL{Scheme: "https", Host: s.baseHost}
		s.httpClient.Jar.SetCookies(u, []*http.Cookie{{Name: "sid", Path: "/", MaxAge: -1}})
	}
}

func (s *atrustPwdSession) finishLogin(ctx context.Context, username string) (*atrustLoginResult, error) {
	resourceData, err := s.clientResource(ctx)
	if err != nil {
		return nil, err
	}
	data, sid := s.clientAuthData(true)
	if sid == "" {
		return nil, errors.New("aTrust 认证成功但未返回有效会话")
	}
	var signKey string
	if s.hasTunnelSignKey {
		signKey = strings.ToUpper(hex.EncodeToString(s.signKey))
	}
	return &atrustLoginResult{ClientData: data, ResourceData: resourceData, Username: username, SID: sid, SignKey: signKey}, nil
}

func (s *atrustPwdSession) clientAuthData(includeSID bool) (auth.ClientAuthData, string) {
	cookieURL := &url.URL{Scheme: "https", Host: s.baseHost}
	var sid string
	var cookies []auth.Cookie
	for _, cookie := range s.httpClient.Jar.Cookies(cookieURL) {
		if cookie.Name == "sid" {
			if !includeSID {
				continue
			}
			sid = cookie.Value
		}
		cookies = append(cookies, auth.Cookie{
			Host:   s.baseHost,
			Scheme: "https",
			Name:   cookie.Name,
			Value:  cookie.Value,
		})
	}
	return auth.ClientAuthData{
		Cookies:           cookies,
		DeviceID:          s.deviceID,
		MACAddresses:      append([]string(nil), s.macAddresses...),
		ServerVersionInfo: s.serverVersionInfo,
	}, sid
}

func (s *atrustPwdSession) continueAuth(ctx context.Context, step atrustAuthStep) (*atrustModifyPwdData, error) {
	if step.Service == "" {
		step = atrustAuthStep{Service: "auth/authCheck"}
	}
	for attempt := 0; attempt < atrustMaxAuthSteps; attempt++ {
		var (
			next atrustAuthStep
			err  error
		)
		switch step.Service {
		case "auth/authCheck":
			data, checkErr := s.authCheck(ctx)
			if checkErr != nil {
				return nil, checkErr
			}
			next = atrustStepFromData(data)
		case "auth/sms":
			next, err = s.completeSMS(ctx, step)
		case "auth/customSms":
			next, err = s.completeCustomSMS(ctx)
		case "auth/totp":
			next, err = s.completeTOTP(ctx)
		case "auth/radius":
			next, err = s.completeRadius(ctx, "auth/token")
		case "auth/challenge":
			next, err = s.completeRadius(ctx, "auth/challenge")
		case "auth/accessCheck":
			next, err = s.requestAuthStep(ctx, http.MethodGet, "auth/accessCheck", step.AuthID, nil)
		case "auth/preEnhancedAuth", "auth/enhancedConfirm", "auth/enhancedDone":
			next, err = s.requestAuthStep(ctx, http.MethodGet, step.Service, step.AuthID, nil)
		case "auth/bindAuthDevice":
			next, err = s.bindAuthDevice(ctx)
		case "auth/modifyPwd":
			if step.PasswordChange == nil {
				return nil, errors.New("网关未返回改密策略信息")
			}
			return step.PasswordChange, nil
		case "auth/token":
			return nil, errors.New("网关要求暂不支持的令牌认证类型")
		default:
			return nil, fmt.Errorf("unsupported next authentication service: %s", step.Service)
		}
		if err != nil {
			return nil, err
		}
		if next.Service == "" {
			return nil, nil
		}
		step = next
	}
	return nil, fmt.Errorf("authentication chain exceeded %d steps", atrustMaxAuthSteps)
}

func (s *atrustPwdSession) endpointStrategy(ctx context.Context) error {
	params := auth.WithSharedParams(url.Values{
		"timing": {"pre-login"},
		"ticket": {s.ticket},
	})
	path := "/controller/v1/public/endpointStrategy?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return err
	}
	s.setHeaders(req, "")
	req.Header.Set("x-csrf-token", s.csrfToken)
	if len(s.signKey) > 0 {
		sig := atrustHMAC(s.signKey, []byte(path))
		req.Header.Set("X-Request-Sig", sig)
		req.Header.Set("x-sdp-signature", sig)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	body, err := s.readBody(resp, "endpointStrategy")
	if err != nil {
		return err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return err
	}
	if re.Code != 0 {
		return fmt.Errorf("endpointStrategy failed with code %d: %s", re.Code, re.Message)
	}
	return nil
}

func (s *atrustPwdSession) withCaptcha(ctx context.Context, process func(graphCheckCode string) (int, error)) error {
	graphCode := ""
	for attempt := 0; attempt <= atrustMaxCaptchaAttempts; attempt++ {
		enable, err := process(graphCode)
		if err != nil {
			return err
		}
		if enable != 1 {
			return nil
		}
		if attempt == atrustMaxCaptchaAttempts {
			break
		}
		if s.ask == nil {
			return errors.New("网关要求图形点选验证码，但当前不支持交互验证")
		}
		img, err := s.fetchCheckCode(ctx)
		if err != nil {
			return err
		}
		if _, err := s.authConfig(ctx); err != nil {
			return err
		}
		ans, err := s.ask(ctx, Challenge{
			Kind:    "click-captcha",
			Message: "按网关要求依次点击图片。",
			Image:   img,
		})
		if err != nil {
			return err
		}
		encoded, err := encodeATrustClickCaptcha(ans, img)
		if err != nil {
			return err
		}
		graphCode = encoded
	}
	return fmt.Errorf("captcha verification failed after %d attempts", atrustMaxCaptchaAttempts)
}

func normalizeATrustPhone(phone string) string {
	phone = strings.TrimSpace(phone)
	if len(phone) != 11 {
		return phone
	}
	for i := 0; i < len(phone); i++ {
		if phone[i] < '0' || phone[i] > '9' {
			return phone
		}
	}
	if phone[0] == '1' && phone[1] >= '3' && phone[1] <= '9' {
		return "86-" + phone
	}
	return phone
}

func (s *atrustPwdSession) loginPrimarySMS(ctx context.Context, phone, domain string) error {
	phone = normalizeATrustPhone(phone)
	if err := s.withCaptcha(ctx, func(graphCode string) (int, error) {
		return s.sendPrimarySMS(ctx, phone, domain, graphCode)
	}); err != nil {
		return err
	}
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:    authchallenge.CodeSMS,
		Message: "Please enter the SMS verification code:",
	})
	if err != nil {
		return fmt.Errorf("complete primary SMS challenge: %w", err)
	}
	if err := s.withCaptcha(ctx, func(graphCode string) (int, error) {
		return s.checkPrimarySMS(ctx, response.Code, phone, domain, graphCode)
	}); err != nil {
		return err
	}
	s.username = phone + "@" + domain
	return nil
}

func (s *atrustPwdSession) sendPrimarySMS(ctx context.Context, phone, domain, graphCode string) (int, error) {
	payload := map[string]any{
		"phone":          phone + "@" + domain,
		"graphCheckCode": graphCode,
	}
	body, err := s.postJSON(ctx, "/passport/v1/public/sendSms", payload, "application/json;charset=utf-8", true)
	if err != nil {
		return 0, err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			GraphCheckCodeEnable int `json:"graphCheckCodeEnable"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return 0, err
	}
	if re.Code != 0 {
		if re.Data.GraphCheckCodeEnable == 1 {
			return 1, nil
		}
		return 0, fmt.Errorf("sendSms failed with code %d: %s", re.Code, re.Message)
	}
	return re.Data.GraphCheckCodeEnable, nil
}

func (s *atrustPwdSession) checkPrimarySMS(ctx context.Context, code, phone, domain, graphCode string) (int, error) {
	payload := map[string]any{
		"code":  code,
		"phone": phone + "@" + domain,
	}
	if graphCode != "" {
		payload["graphCheckCode"] = graphCode
	}
	body, err := s.postJSON(ctx, "/passport/v1/auth/smsCheckCode", payload, "application/json;charset=utf-8", true)
	if err != nil {
		return 0, err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Ticket               string `json:"ticket"`
			GraphCheckCodeEnable int    `json:"graphCheckCodeEnable"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return 0, err
	}
	if re.Code != 0 {
		if re.Data.GraphCheckCodeEnable == 1 {
			return 1, nil
		}
		return 0, fmt.Errorf("SMS authentication failed with code %d: %s", re.Code, re.Message)
	}
	if re.Data.Ticket == "" && re.Data.GraphCheckCodeEnable == 0 {
		return 0, errors.New("SMS authentication succeeded without a ticket")
	}
	if re.Data.Ticket != "" {
		s.ticket = re.Data.Ticket
	}
	return re.Data.GraphCheckCodeEnable, nil
}

func (s *atrustPwdSession) completeSMS(ctx context.Context, step atrustAuthStep) (atrustAuthStep, error) {
	if step.SMSMode == atrustSMSWithAuthID {
		if _, err := s.authConfigWith(ctx, configSecondary); err != nil {
			return atrustAuthStep{}, err
		}
	}
	if numbers, err := s.phoneNumbers(ctx, step.AuthID); err == nil && len(numbers) > 0 {
		// The prompt stays generic; phone numbers are logged by the upstream CLI only.
		_ = numbers
	}
	if err := s.sendSecondarySMS(ctx, step); err != nil {
		return atrustAuthStep{}, err
	}
	if step.SMSMode == atrustSMSWithoutAuthID {
		if _, err := s.authConfigWith(ctx, configSecondary); err != nil {
			return atrustAuthStep{}, err
		}
	}
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:                 authchallenge.CodeSMS,
		Message:              "Please enter the SMS verification code:",
		CanSkipSecondaryAuth: true,
	})
	if err != nil {
		return atrustAuthStep{}, fmt.Errorf("complete secondary SMS challenge: %w", err)
	}
	return s.checkSecondarySMS(ctx, step, response.Code, response.SkipSecondaryAuth)
}

func (s *atrustPwdSession) phoneNumbers(ctx context.Context, authID string) ([]string, error) {
	params := auth.WithSharedParams(nil)
	if authID != "" {
		params.Set("authId", authID)
	}
	body, err := s.getJSON(ctx, "/passport/v1/public/phoneNumber", params, "phoneNumber")
	if err != nil {
		return nil, err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			PhoneNumber         json.RawMessage `json:"phoneNumber"`
			MaskIdentifierValue string          `json:"maskIdentifierValue"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return nil, err
	}
	if re.Code != 0 {
		return nil, fmt.Errorf("phoneNumber failed with code %d: %s", re.Code, re.Message)
	}
	raw := bytes.TrimSpace(re.Data.PhoneNumber)
	var numbers []string
	if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if raw[0] == '[' {
			if err := json.Unmarshal(raw, &numbers); err != nil {
				return nil, fmt.Errorf("parse phoneNumber list: %w", err)
			}
		} else {
			var number string
			if err := json.Unmarshal(raw, &number); err != nil {
				return nil, fmt.Errorf("parse phoneNumber: %w", err)
			}
			if number != "" {
				numbers = append(numbers, number)
			}
		}
	}
	if len(numbers) == 0 && re.Data.MaskIdentifierValue != "" {
		numbers = append(numbers, re.Data.MaskIdentifierValue)
	}
	return numbers, nil
}

func (s *atrustPwdSession) sendSecondarySMS(ctx context.Context, step atrustAuthStep) error {
	extra := url.Values{"action": {"sendsms"}}
	switch step.SMSMode {
	case atrustSMSWithAuthID:
		if step.AuthID == "" {
			return errors.New("SMS authentication requires authId")
		}
		extra.Set("isPrevEffect", "0")
		extra.Set("taskId", "")
		extra.Set("authId", step.AuthID)
	case atrustSMSWithoutAuthID:
	default:
		return errors.New("unknown SMS authentication mode")
	}
	body, err := s.getJSON(ctx, "/passport/v1/auth/sms", auth.WithSharedParams(extra), "authSms")
	if err != nil {
		return err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Tips string `json:"tips"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return err
	}
	if re.Code != 0 && re.Code != 75500401 {
		return fmt.Errorf("authSms failed with code %d: %s", re.Code, re.Message)
	}
	return nil
}

func (s *atrustPwdSession) checkSecondarySMS(ctx context.Context, step atrustAuthStep, code string, skip bool) (atrustAuthStep, error) {
	skipValue := "0"
	if skip {
		skipValue = "1"
	}
	params := auth.WithSharedParams(url.Values{"action": {"checkcode"}})
	path := "/passport/v1/auth/sms?" + params.Encode()
	var (
		body        []byte
		contentType string
		err         error
	)
	switch step.SMSMode {
	case atrustSMSWithoutAuthID:
		form := url.Values{"code": {code}, "skipSecondaryAuth": {skipValue}}
		contentType = "application/x-www-form-urlencoded"
		body, err = s.doRaw(ctx, http.MethodPost, path, []byte(form.Encode()), contentType)
	case atrustSMSWithAuthID:
		if step.AuthID == "" {
			return atrustAuthStep{}, errors.New("SMS authentication requires authId")
		}
		payload := map[string]any{
			"isPrevEffect":      false,
			"code":              code,
			"skipSecondaryAuth": skipValue,
			"taskId":            "",
			"authId":            step.AuthID,
		}
		contentType = "application/json;charset=utf-8"
		raw, err := json.Marshal(payload)
		if err != nil {
			return atrustAuthStep{}, err
		}
		body, err = s.doRaw(ctx, http.MethodPost, path, raw, contentType)
	default:
		return atrustAuthStep{}, errors.New("unknown SMS authentication mode")
	}
	if err != nil {
		return atrustAuthStep{}, err
	}
	var re struct {
		Code    int                 `json:"code"`
		Message string              `json:"message"`
		Data    atrustModifyPwdData `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return atrustAuthStep{}, err
	}
	if re.Code != 0 {
		return atrustAuthStep{}, fmt.Errorf("smsCheckCode failed with code %d: %s", re.Code, re.Message)
	}
	return atrustStepFromData(re.Data), nil
}

func (s *atrustPwdSession) completeCustomSMS(ctx context.Context) (atrustAuthStep, error) {
	if err := s.sendCustomSMS(ctx); err != nil {
		return atrustAuthStep{}, err
	}
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:                 authchallenge.CodeSMS,
		Message:              "Please enter the SMS verification code:",
		CanSkipSecondaryAuth: true,
	})
	if err != nil {
		return atrustAuthStep{}, fmt.Errorf("complete custom SMS challenge: %w", err)
	}
	return s.checkCustomSMS(ctx, response.Code, response.SkipSecondaryAuth)
}

func (s *atrustPwdSession) sendCustomSMS(ctx context.Context) error {
	payload := map[string]any{"isPrevEffect": "0", "taskId": ""}
	path := "/passport/v1/auth/customSms?" + auth.WithSharedParams(url.Values{"action": {"sendcustomsms"}}).Encode()
	body, err := s.postJSON(ctx, path, payload, "application/json;charset=utf-8", false)
	if err != nil {
		return err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return err
	}
	if re.Code != 0 {
		return fmt.Errorf("sendCustomSMS failed with code %d: %s", re.Code, re.Message)
	}
	return nil
}

func (s *atrustPwdSession) checkCustomSMS(ctx context.Context, code string, skip bool) (atrustAuthStep, error) {
	skipValue := "0"
	if skip {
		skipValue = "1"
	}
	payload := map[string]any{
		"isPrevEffect":      false,
		"customCode":        code,
		"skipSecondaryAuth": skipValue,
		"taskId":            "",
	}
	path := "/passport/v1/auth/customSms?" + auth.WithSharedParams(url.Values{"action": {"checkcustomcode"}}).Encode()
	body, err := s.postJSON(ctx, path, payload, "application/json;charset=utf-8", false)
	if err != nil {
		return atrustAuthStep{}, err
	}
	var re struct {
		Code    int                 `json:"code"`
		Message string              `json:"message"`
		Data    atrustModifyPwdData `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return atrustAuthStep{}, err
	}
	if re.Code != 0 {
		return atrustAuthStep{}, fmt.Errorf("customSMSCheckCode failed with code %d: %s", re.Code, re.Message)
	}
	return atrustStepFromData(re.Data), nil
}

func (s *atrustPwdSession) completeTOTP(ctx context.Context) (atrustAuthStep, error) {
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:                 authchallenge.CodeTOTP,
		Message:              "Please enter the TOTP token:",
		CanSkipSecondaryAuth: true,
	})
	if err != nil {
		return atrustAuthStep{}, fmt.Errorf("complete TOTP challenge: %w", err)
	}
	payload := map[string]any{
		"action":            "auth",
		"totpToken":         response.Code,
		"isPrevEffect":      false,
		"skipSecondaryAuth": atrustBoolInt(response.SkipSecondaryAuth),
	}
	s.addUsername(payload)
	return s.submitToken(ctx, "auth/token", payload)
}

func (s *atrustPwdSession) completeRadius(ctx context.Context, service string) (atrustAuthStep, error) {
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:                 authchallenge.CodeRadius,
		Message:              "Please enter the RADIUS token:",
		CanSkipSecondaryAuth: true,
	})
	if err != nil {
		return atrustAuthStep{}, fmt.Errorf("complete RADIUS challenge: %w", err)
	}
	payload := map[string]any{}
	if service == "auth/challenge" {
		encryptedToken, err := s.encrypt(response.Code)
		if err != nil {
			return atrustAuthStep{}, fmt.Errorf("encrypt RADIUS token: %w", err)
		}
		payload["radiusToken"] = encryptedToken
	} else {
		payload["radiusToken"] = response.Code
		payload["skipSecondaryAuth"] = atrustBoolInt(response.SkipSecondaryAuth)
	}
	s.addUsername(payload)
	return s.submitToken(ctx, service, payload)
}

func (s *atrustPwdSession) addUsername(payload map[string]any) {
	if s.username != "" {
		payload["username"] = s.username
	}
}

func atrustBoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *atrustPwdSession) submitToken(ctx context.Context, service string, payload map[string]any) (atrustAuthStep, error) {
	if service != "auth/token" && service != "auth/challenge" {
		return atrustAuthStep{}, fmt.Errorf("unsupported token authentication service: %s", service)
	}
	body, err := s.postJSON(ctx, "/passport/v1/"+service, payload, "application/json;charset=utf-8", true)
	if err != nil {
		return atrustAuthStep{}, err
	}
	var re struct {
		Code    int                 `json:"code"`
		Message string              `json:"message"`
		Data    atrustModifyPwdData `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return atrustAuthStep{}, err
	}
	if re.Code != 0 {
		return atrustAuthStep{}, fmt.Errorf("token authentication failed with code %d: %s", re.Code, re.Message)
	}
	return atrustStepFromData(re.Data), nil
}

func (s *atrustPwdSession) requestAuthStep(ctx context.Context, method, service, authID string, body []byte) (atrustAuthStep, error) {
	params := auth.WithSharedParams(nil)
	if authID != "" {
		params.Set("authId", authID)
	}
	path := "/passport/v1/" + service + "?" + params.Encode()
	var (
		raw         []byte
		contentType string
		err         error
	)
	if body != nil {
		contentType = "application/json;charset=utf-8"
	}
	raw, err = s.doRaw(ctx, method, path, body, contentType, service != "auth/accessCheck")
	if err != nil {
		return atrustAuthStep{}, err
	}
	var re struct {
		Code    int                 `json:"code"`
		Message string              `json:"message"`
		Data    atrustModifyPwdData `json:"data"`
	}
	if err := json.Unmarshal(raw, &re); err != nil {
		return atrustAuthStep{}, err
	}
	if re.Code != 0 {
		return atrustAuthStep{}, fmt.Errorf("%s failed with code %d: %s", service, re.Code, re.Message)
	}
	return atrustStepFromData(re.Data), nil
}

type atrustBindAuthDeviceResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		NextService       string                    `json:"nextService"`
		NextServiceList   []atrustAuthServiceInfo   `json:"nextServiceList"`
		BindStatus        int                       `json:"bindStatus"`
		CurBindNum        int                       `json:"curBindNum"`
		BindNumLimit      int                       `json:"bindNumLimit"`
		TrustedDeviceList []atrustTrustedDeviceInfo `json:"trustedDeviceList"`
	} `json:"data"`
}

type atrustTrustedDeviceInfo struct {
	ID         string `json:"id"`
	DeviceName string `json:"deviceName"`
	DeviceType string `json:"deviceType"`
	OS         string `json:"os"`
	BindTime   string `json:"bindTime"`
}

func (s *atrustPwdSession) bindAuthDevice(ctx context.Context) (atrustAuthStep, error) {
	if s.saveBindingIdentity != nil {
		if err := s.saveBindingIdentity(); err != nil {
			return atrustAuthStep{}, err
		}
		s.saveBindingIdentity = nil
	}
	var reason string
	result, err := s.requestBindAuthDevice(ctx, "[]", &reason)
	if err != nil {
		return atrustAuthStep{}, err
	}
	if result.Data.BindStatus != 1 {
		return atrustStepFromData(atrustModifyPwdData{NextService: result.Data.NextService, NextServiceList: result.Data.NextServiceList}), nil
	}
	if len(result.Data.TrustedDeviceList) == 0 {
		return atrustAuthStep{}, errors.New("受信任设备已达上限，网关未提供可解绑设备，请联系管理员")
	}
	need := max(1, result.Data.CurBindNum-result.Data.BindNumLimit+1)
	if need > len(result.Data.TrustedDeviceList) {
		return atrustAuthStep{}, errors.New("可解绑设备不足，请联系管理员调整受信任设备数量")
	}
	var message strings.Builder
	if result.Message != "" {
		fmt.Fprintf(&message, "%s\n", sanitizeDetail(result.Message, 140))
	}
	for i, device := range result.Data.TrustedDeviceList {
		name := device.DeviceName
		if name == "" {
			name = device.ID
		}
		fmt.Fprintf(&message, "%d) %s\n", i+1, sanitizeDetail(strings.Join([]string{name, device.OS, device.DeviceType, device.BindTime}, " "), 120))
	}
	fmt.Fprintf(&message, "已绑定 %d 台，上限 %d 台，请选 %d 台解绑。", result.Data.CurBindNum, result.Data.BindNumLimit, need)
	response, err := s.promptCode(authchallenge.CodeChallenge{
		Kind:    authchallenge.CodeDevice,
		Message: message.String(),
	})
	if err != nil {
		return atrustAuthStep{}, fmt.Errorf("complete trusted device challenge: %w", err)
	}
	numbers := strings.Split(strings.ReplaceAll(response.Code, "，", ","), ",")
	if len(numbers) != need {
		return atrustAuthStep{}, fmt.Errorf("请输入 %d 个要解绑的设备序号", need)
	}
	unbindIDs := make([]string, 0, need)
	selected := make(map[string]bool, need)
	for _, number := range numbers {
		index, err := strconv.Atoi(strings.TrimSpace(number))
		if err != nil || index < 1 || index > len(result.Data.TrustedDeviceList) {
			return atrustAuthStep{}, errors.New("解绑设备序号无效")
		}
		id := result.Data.TrustedDeviceList[index-1].ID
		if strings.TrimSpace(id) == "" || selected[id] {
			return atrustAuthStep{}, errors.New("解绑设备重复或缺少标识，未提交解绑请求")
		}
		selected[id] = true
		unbindIDs = append(unbindIDs, id)
	}
	unbindList, err := json.Marshal(unbindIDs)
	if err != nil {
		return atrustAuthStep{}, err
	}
	result, err = s.requestBindAuthDevice(ctx, string(unbindList), &reason)
	if err != nil {
		return atrustAuthStep{}, err
	}
	if result.Data.BindStatus == 1 {
		return atrustAuthStep{}, errors.New("网关仍要求解绑设备，请检查绑定状态或联系管理员")
	}
	return atrustStepFromData(atrustModifyPwdData{NextService: result.Data.NextService, NextServiceList: result.Data.NextServiceList}), nil
}

// Sangfor's trusted-device flow distinguishes self-service binding from an
// approval request. Only ask for a reason when required by this gateway.
const (
	bindReasonRequired = 75500004
	bindLimitReached   = 75500311
	bindPending        = 75500501
)

var ErrDeviceApprovalPending = errors.New("受信任设备绑定申请已提交，请等待管理员审批后再登录（75500501）")

func ValidateBindingReason(reason string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(reason)); n < 5 || n > 512 {
		return errors.New("申请理由须为 5 至 512 个字符")
	}
	return nil
}

func (s *atrustPwdSession) requestBindAuthDevice(ctx context.Context, unbindList string, reason *string) (atrustBindAuthDeviceResponse, error) {
	result, err := s.postBinding(ctx, unbindList, *reason)
	if err != nil {
		return atrustBindAuthDeviceResponse{}, err
	}
	if result.Code == bindReasonRequired && *reason == "" && s.ask != nil {
		answer, err := s.ask(ctx, Challenge{
			Kind:    "device-reason",
			Message: "网关要求填写绑定本机的理由，提交后由管理员审批。请勿填写密码或验证码。",
		})
		if err != nil {
			return atrustBindAuthDeviceResponse{}, err
		}
		if err := ValidateBindingReason(answer.Text); err != nil {
			return atrustBindAuthDeviceResponse{}, err
		}
		*reason = strings.TrimSpace(answer.Text)
		result, err = s.postBinding(ctx, unbindList, *reason)
		if err != nil {
			return atrustBindAuthDeviceResponse{}, err
		}
	}
	switch result.Code {
	case 0:
		return result, nil
	case bindReasonRequired:
		return atrustBindAuthDeviceResponse{}, errors.New("绑定受信任设备需要至少 5 个字符的申请理由（错误码 75500004）")
	case bindPending:
		return atrustBindAuthDeviceResponse{}, ErrDeviceApprovalPending
	case bindLimitReached:
		if result.Data.BindStatus == 1 && len(result.Data.TrustedDeviceList) > 0 {
			return result, nil
		}
		return atrustBindAuthDeviceResponse{}, errors.New("受信任设备已达上限，请联系管理员解绑（错误码 75500311）")
	}
	message := result.Message
	if *reason != "" {
		message = strings.ReplaceAll(message, *reason, "[redacted]")
	}
	return atrustBindAuthDeviceResponse{}, fmt.Errorf("bindAuthDevice failed with code %d: %s", result.Code, message)
}

func (s *atrustPwdSession) postBinding(ctx context.Context, unbindList, reason string) (atrustBindAuthDeviceResponse, error) {
	body, err := json.Marshal(map[string]string{"unbindList": unbindList, "reason": reason})
	if err != nil {
		return atrustBindAuthDeviceResponse{}, err
	}
	raw, err := s.doRaw(ctx, http.MethodPost, "/passport/v1/auth/bindAuthDevice?"+auth.WithSharedParams(nil).Encode(), body, "application/json;charset=utf-8")
	if err != nil {
		return atrustBindAuthDeviceResponse{}, err
	}
	var result atrustBindAuthDeviceResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return atrustBindAuthDeviceResponse{}, err
	}
	return result, nil
}

func (s *atrustPwdSession) loginCAS(ctx context.Context, loginURL, domain string) error {
	callback, err := s.externalLoginCallback(authchallenge.ExternalLoginChallenge{
		Kind:     authchallenge.ExternalLoginCAS,
		LoginURL: loginURL,
		Message:  "Please enter the callback url:",
	})
	if err != nil {
		return err
	}
	if err := s.externalAuthRedirect(ctx, callback, "/passport/v1/auth/cas"); err != nil {
		return err
	}
	_, err = s.authConfigWith(ctx, configCallback)
	return err
}

func (s *atrustPwdSession) loginHTTPSOAuth2(ctx context.Context, loginURL, domain string) error {
	callback, err := s.externalLoginCallback(authchallenge.ExternalLoginChallenge{
		Kind:     authchallenge.ExternalLoginOAuth2,
		LoginURL: loginURL,
		Message:  "Please enter the callback URL:",
	})
	if err != nil {
		return err
	}
	if err := s.externalAuthRedirect(ctx, callback, "/passport/v1/auth/httpsOauth2"); err != nil {
		return err
	}
	_, err = s.authConfigWith(ctx, configCallback)
	return err
}

func (s *atrustPwdSession) externalLoginCallback(challenge authchallenge.ExternalLoginChallenge) (string, error) {
	if s.challenges == nil {
		return "", errors.New("登录需要用户验证")
	}
	response, err := s.challenges.HandleExternalLogin(challenge)
	if err != nil {
		return "", err
	}
	return response.CallbackURL, nil
}

func (s *atrustPwdSession) externalAuthRedirect(ctx context.Context, callback, expectedPath string) error {
	parsed, err := url.Parse(callback)
	if err != nil {
		return err
	}
	if parsed.Path != expectedPath {
		return fmt.Errorf("invalid callback url: path not match")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, callback, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", auth.UserAgent)
	req.Header.Set("x-csrf-token", s.csrfToken)
	req.Header.Set("x-sdp-traceid", atrustRandHex(8))
	previous := s.httpClient.CheckRedirect
	s.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	defer func() { s.httpClient.CheckRedirect = previous }()
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusFound {
		return fmt.Errorf("invalid status code: %d", resp.StatusCode)
	}
	ticket, err := parseATrustPortalTicket(resp.Header.Get("Location"), s.baseHost)
	if err != nil {
		return err
	}
	s.ticket = ticket
	return nil
}

func parseATrustPortalTicket(location, baseHost string) (string, error) {
	location = strings.TrimSpace(location)
	redirect, err := url.Parse(location)
	if err != nil {
		return "", err
	}
	base := &url.URL{Scheme: "https", Host: strings.TrimSpace(baseHost)}
	redirect = resolveGatewayRelative(location, redirect, base)
	if !isHTTPS(redirect) {
		return "", errors.New("invalid redirect url: scheme not https")
	}
	if !isHTTPS(base) || !sameGateway(redirect, base) {
		return "", errors.New("invalid redirect url: host not match")
	}
	if redirect.Path != "/portal/shortcut.html" {
		return "", errors.New("invalid redirect url: path not match")
	}
	data := redirect.Query().Get("data")
	if data == "" {
		return "", errors.New("invalid redirect url: data not found")
	}
	var payload struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return "", err
	}
	if payload.Ticket == "" {
		return "", errors.New("invalid portal data: ticket not found")
	}
	return payload.Ticket, nil
}

func (s *atrustPwdSession) onlineInfo(ctx context.Context) (string, error) {
	body, err := s.getJSON(ctx, "/passport/v1/user/onlineInfo", auth.WithSharedParams(nil), "onlineInfo")
	if err != nil {
		return "", err
	}
	var re struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Username string `json:"username"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &re); err != nil {
		return "", err
	}
	if re.Code != 0 {
		return "", fmt.Errorf("onlineInfo failed with code %d: %s", re.Code, re.Message)
	}
	return re.Data.Username, nil
}

func (s *atrustPwdSession) clientResource(ctx context.Context) ([]byte, error) {
	payload := map[string]any{
		"resourceType": map[string]any{
			"sdpPolicy":       map[string]any{},
			"appList":         map[string]any{},
			"favoriteAppList": map[string]any{},
			"featureCenter":   map[string]any{},
			"uemSpace": map[string]any{
				"params": map[string]string{"action": "login"},
			},
		},
	}
	body, err := s.postJSONLimit(ctx, "/controller/v1/user/clientResource", payload, "application/json;charset=utf-8", false, atrustMaxClientResourceBytes)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (s *atrustPwdSession) promptCode(challenge authchallenge.CodeChallenge) (authchallenge.CodeResponse, error) {
	if s.challenges == nil {
		return authchallenge.CodeResponse{}, errors.New("登录需要用户验证")
	}
	return s.challenges.HandleCodeChallenge(challenge)
}

func (s *atrustPwdSession) getJSON(ctx context.Context, path string, params url.Values, op string) ([]byte, error) {
	u := s.baseURL + path
	if params != nil {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	s.setHeaders(req, "")
	req.Header.Set("x-csrf-token", s.csrfToken)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	return s.readBody(resp, op)
}

func (s *atrustPwdSession) postJSON(ctx context.Context, path string, payload any, contentType string, withEnv bool) ([]byte, error) {
	return s.postJSONLimit(ctx, path, payload, contentType, withEnv, atrustMaxResponseBytes)
}

func (s *atrustPwdSession) postJSONLimit(ctx context.Context, path string, payload any, contentType string, withEnv bool, maxBytes int64) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return s.doRawLimit(ctx, http.MethodPost, path, raw, contentType, withEnv, maxBytes)
}

func (s *atrustPwdSession) doRaw(ctx context.Context, method, path string, body []byte, contentType string, withEnv ...bool) ([]byte, error) {
	return s.doRawLimit(ctx, method, path, body, contentType, len(withEnv) > 0 && withEnv[0], atrustMaxResponseBytes)
}

func (s *atrustPwdSession) doRawLimit(ctx context.Context, method, path string, body []byte, contentType string, withEnv bool, maxBytes int64) ([]byte, error) {
	u := s.baseURL + path
	if !strings.Contains(path, "?") {
		u = s.baseURL + path + "?" + auth.WithSharedParams(nil).Encode()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, err
	}
	s.setHeaders(req, contentType)
	req.Header.Set("x-csrf-token", s.csrfToken)
	if withEnv {
		req.Header.Set("x-sdp-env", s.env)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	return s.readBodyLimit(resp, strings.TrimPrefix(path, "/"), maxBytes)
}
