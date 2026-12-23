package sms

import (
	"fmt"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	sms "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms/v20210111"
)

// TencentSender sends SMS via Tencent Cloud SMS API.
type TencentSender struct {
	client     *sms.Client
	appID      string
	signName   string
	templateID string
}

func NewTencentSender(secretID, secretKey, appID, signName, templateID string) (*TencentSender, error) {
	cred := common.NewCredential(secretID, secretKey)
	cpf := profile.NewClientProfile()
	cpf.HttpProfile.Endpoint = "sms.tencentcloudapi.com"
	client, err := sms.NewClient(cred, "ap-beijing", cpf)
	if err != nil {
		return nil, fmt.Errorf("create tencent sms client: %w", err)
	}
	return &TencentSender{
		client:     client,
		appID:      appID,
		signName:   signName,
		templateID: templateID,
	}, nil
}

func (s *TencentSender) Send(phone, code string) error {
	req := sms.NewSendSmsRequest()
	req.PhoneNumberSet = common.StringPtrs([]string{"+86" + phone})
	req.SmsSdkAppId = common.StringPtr(s.appID)
	req.SignName = common.StringPtr(s.signName)
	req.TemplateId = common.StringPtr(s.templateID)
	req.TemplateParamSet = common.StringPtrs([]string{code})

	resp, err := s.client.SendSms(req)
	if err != nil {
		return fmt.Errorf("tencent sms send: %w", err)
	}
	if len(resp.Response.SendStatusSet) == 0 {
		return fmt.Errorf("tencent sms: empty response")
	}
	status := resp.Response.SendStatusSet[0]
	if *status.Code != "Ok" {
		return fmt.Errorf("tencent sms error: %s", *status.Message)
	}
	return nil
}

// SendTemplate sends any approved template, for messages other than login
// codes — such as telling an owner their storage node has gone offline.
func (s *TencentSender) SendTemplate(phone, templateID string, params []string) error {
	req := sms.NewSendSmsRequest()
	req.PhoneNumberSet = common.StringPtrs([]string{"+86" + phone})
	req.SmsSdkAppId = common.StringPtr(s.appID)
	req.SignName = common.StringPtr(s.signName)
	req.TemplateId = common.StringPtr(templateID)
	req.TemplateParamSet = common.StringPtrs(params)

	resp, err := s.client.SendSms(req)
	if err != nil {
		return fmt.Errorf("tencent sms send: %w", err)
	}
	if len(resp.Response.SendStatusSet) == 0 {
		return fmt.Errorf("tencent sms: empty response")
	}
	if status := resp.Response.SendStatusSet[0]; *status.Code != "Ok" {
		return fmt.Errorf("tencent sms error: %s", *status.Message)
	}
	return nil
}
