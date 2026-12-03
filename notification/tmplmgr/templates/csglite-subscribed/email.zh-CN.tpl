{{/* title section */}}
用户订阅 CSGLite 通知
---
{{/* content section */}}
<!DOCTYPE html>
<html lang="zh-CN">
<head>
    <meta charset="utf-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
</head>
<body style="margin:0;padding:0;background-color:#F2F4F7;font-family:'Helvetica Neue',Helvetica,'PingFang SC','Hiragino Sans GB','Microsoft YaHei','微软雅黑',Arial,sans-serif;">
    <div style="background-color:#F2F4F7;padding:32px 12px;">
        <table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:600px;margin:0 auto;">
            <tr>
                <td style="background-color:#FFFFFF;border-radius:12px;overflow:hidden;border:1px solid #EAECF0;box-shadow:0px 1px 2px 0px rgba(16,24,40,0.05);">
                    <table role="presentation" width="100%" cellpadding="0" cellspacing="0">
                        <tr>
                            <td style="background:linear-gradient(135deg,#3250BD 0%,#223B99 100%);padding:28px 32px;">
                                <div style="color:#FFFFFF;font-size:18px;font-weight:600;line-height:28px;">用户订阅 CSGLite 通知</div>
                                <div style="color:#ACBDFF;font-size:13px;line-height:20px;margin-top:4px;">有个人用户订阅了 CSGLite，请及时跟进</div>
                            </td>
                        </tr>
                    </table>

                    <table role="presentation" width="100%" cellpadding="0" cellspacing="0">
                        <tr>
                            <td style="padding:32px;">
                                <table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="border:1px solid #EAECF0;border-radius:8px;overflow:hidden;">
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;width:96px;">用户名</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.user_name}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">用户 UUID</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.user_uuid}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">邮箱</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.email}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">手机号</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{if .phone}}{{.phone}}{{else}}未绑定{{end}}</td>
                                    </tr>
                                    {{if .registered_at}}
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">注册时间</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.registered_at}}</td>
                                    </tr>
                                    {{end}}
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">本次订阅时间</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.subscribed_at}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">订阅套餐</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.resource_id}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">订阅周期</td>
                                        <td style="padding:12px 16px;color:#101828;font-size:14px;line-height:22px;">{{.period_start}} 至 {{.period_end}}</td>
                                    </tr>
                                    <tr>
                                        <td style="padding:12px 16px;background-color:#F9FAFB;color:#667085;font-size:13px;line-height:18px;">累计支付</td>
                                        <td style="padding:12px 16px;color:#3250BD;font-size:14px;line-height:22px;font-weight:600;">¥{{.amount}}</td>
                                    </tr>
                                </table>

                                {{if .user_info_url}}
                                <div style="text-align:center;margin:28px 0 12px;">
                                    <a href="{{.user_info_url}}" style="display:inline-block;background-color:#3250BD;color:#FFFFFF;text-decoration:none;font-size:15px;font-weight:600;line-height:20px;padding:12px 48px;border-radius:8px;">查看用户信息</a>
                                </div>
                                <p style="text-align:center;margin:0;color:#98A2B3;font-size:12px;line-height:18px;">如无法点击，请复制以下链接到浏览器打开：<br><span style="word-break:break-all;color:#3250BD;">{{.user_info_url}}</span></p>
                                {{end}}
                            </td>
                        </tr>
                    </table>

                    <table role="presentation" width="100%" cellpadding="0" cellspacing="0">
                        <tr>
                            <td style="padding:20px 32px;border-top:1px solid #EAECF0;color:#667085;font-size:12px;line-height:20px;">
                                此邮件由系统自动发送，请勿直接回复。如有疑问，请联系客服。
                            </td>
                        </tr>
                    </table>
                </td>
            </tr>
        </table>
        <p style="text-align:center;color:#98A2B3;font-size:12px;margin:16px 0 0;">CSGHub</p>
    </div>
</body>
</html>
