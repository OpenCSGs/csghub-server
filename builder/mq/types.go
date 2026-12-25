package mq

import "time"

const (
	NotifySubChangeSubject  string = "accounting.notify.subscription"
	NotifyStopDeploySubject string = "accounting.notify.stopdeploy"

	// Receive fee message subject
	// FeeRequestSubject string = "accounting.fee.>"
	// Send fee message subject
	FeeSendSubject   string = "accounting.fee.credit"
	TokenSendSubject string = "accounting.fee.token"
	QuotaSendSubject string = "accounting.fee.quota"
	// SubscriptionSendSubject string = "accounting.fee.subscription"

	// Receive metering data subject
	// MeterRequestSubject string = "accounting.metering.>"
	// Send metering data subject
	MeterDurationSendSubject string = "accounting.metering.duration"
	MeterTokenSendSubject    string = "accounting.metering.token"
	MeterQuotaSendSubject    string = "accounting.metering.quota"

	// OrderExpiredSubject    string = "accounting.order.expired"
	RechargeSucceedSubject string = "accounting.recharge.succeed"

	DLQFeeSubject      string = "accounting.dlq.fee"
	DLQMeterSubject    string = "accounting.dlq.meter"
	DLQRechargeSubject string = "accounting.dlq.recharge"

	HighPriorityMsgSubject   string = "notification.message.high"
	NormalPriorityMsgSubject string = "notification.message.normal"

	AgentSessionHistoryMsgSubject string = "agent.session.history.message"
	LLMLogSubject                 string = "aigateway.llmlog"
	HTTPArchiveSubject            string = "aigateway.http_archive"

	LfsXnetProcessedSubject string = "xnet.lfs.processed"

	LfsMigrationSubject string = "xnet.lfs.migrate"
	LfsProgressSubject  string = "xnet.lfs.progress"
	LfsResultSubject    string = "xnet.lfs.result"

	ActivityLogSendSubject string = "activity.log.send"

	// Deploy upstream sync subjects.
	// Published by deploy lifecycle handlers (running/stop/delete) and
	// consumed by the AIGateway upstream sync consumer to keep the
	// ai_gateway_upstreams table in sync with deploys.
	DeployUpstreamSyncRunningSubject string = "aigateway.upstream.sync.running"
	DeployUpstreamSyncStopSubject    string = "aigateway.upstream.sync.stop"
	DeployUpstreamSyncDeleteSubject  string = "aigateway.upstream.sync.delete"
)

type MQGroup struct {
	StreamName   string
	ConsumerName string
}

var (
	MeteringEventGroup = MQGroup{
		StreamName:   "meteringEventStream",            // metering event stream name
		ConsumerName: "metertingServerDurableConsumer", // metering event consumer name
	}
	AccountingEventGroup = MQGroup{
		StreamName:   "accountingEventStream",           // fee request stream name
		ConsumerName: "accountingServerDurableConsumer", // fee request consumer name
	}
	AccountingNotifyGroup = MQGroup{
		StreamName:   "accountingNotifyStream",          // notify stream name
		ConsumerName: "accountingNotifyDurableConsumer", // notify consumer name
	}
	AccountingDlqGroup = MQGroup{
		StreamName:   "accountingDlqStream",          // dlq
		ConsumerName: "accountingDlqDurableConsumer", // dlq consumer name
	}
	AccountingOrderGroup = MQGroup{
		StreamName:   "accountingOrderStream",          // order stream name
		ConsumerName: "accountingOrderDurableConsumer", // order consumer name
	}
	RechargeGroup = MQGroup{
		StreamName:   "rechargeStream",          // recharge stream name
		ConsumerName: "rechargeDurableConsumer", // recharge consumer name
	}
	DeployServiceUpdateGroup = MQGroup{
		StreamName:   "deployServiceUpdateStream", // deploy service update stream name
		ConsumerName: "deployServiceUpdateConsumer",
	}
	SiteInternalMailGroup = MQGroup{
		StreamName:   "siteInternalMailStream",
		ConsumerName: "siteInternalMailConsumer", // site internal mail consumer name
	}
	HighPriorityMsgGroup = MQGroup{
		StreamName:   "highPriorityMsgStream",
		ConsumerName: "highPriorityMsgConsumer",
	}
	NormalPriorityMsgGroup = MQGroup{
		StreamName:   "normalPriorityMsgStream",
		ConsumerName: "normalPriorityMsgConsumer", // normal priority message consumer name
	}
	WebhookEventGroup = MQGroup{
		StreamName:   "webhookEventStream", // webhook event stream name
		ConsumerName: "webhookEventConsumer",
	}
	AgentSessionHistoryMsgGroup = MQGroup{
		StreamName:   "agentSessionHistoryMsgStream",
		ConsumerName: "agentSessionHistoryMsgConsumer",
	}
	HTTPArchiveGroup = MQGroup{StreamName: "httpArchiveStream", ConsumerName: "httpArchiveConsumer"}
	LLMLogGroup      = MQGroup{
		StreamName:   "llmLogStream",
		ConsumerName: "llmLogConsumer",
	}
	LfsXnetResultGroup = MQGroup{
		StreamName:   "lfsResultStreamClient",
		ConsumerName: "lfsResultConsumerClient",
	}
	LfsXnetProgressGroup = MQGroup{
		StreamName:   "lfsProgressStreamClient",
		ConsumerName: "lfsProgressConsumerClient",
	}
	LfsXnetMigrateGroup = MQGroup{
		StreamName:   "lfsMigrationStream",
		ConsumerName: "lfsMigrationConsumer",
	}
	ActivityLogGroup = MQGroup{
		StreamName:   "activityLogStream",
		ConsumerName: "activityLogConsumer",
	}
	DeployUpstreamSyncGroup = MQGroup{
		StreamName:   "deployUpstreamSyncStream",
		ConsumerName: "deployUpstreamSyncConsumer",
	}
)

type MessageMeta struct {
	Topic string
	Acker MessageAcker
}

type MessageAcker interface {
	Ack() error
	Nak() error
	InProgress() error
}

type MessageCallback func(raw []byte, meta MessageMeta) error

type SubscribeParams struct {
	Group                  MQGroup
	Topics                 []string
	AutoACK                bool // auto acknowledge message after callback success
	IsRedeliverForCBFailed bool // whether or not redeliver message for callback return error
	Callback               MessageCallback
	// MaxBytes sets the stream's maximum size in bytes.
	// Non-positive values are handled by the message queue implementation.
	MaxBytes int64
	// MaxAge sets the stream's maximum message age.
	// Zero value is handled by the message queue implementation.
	MaxAge time.Duration
	// AckWait configures how long JetStream waits for an explicit ACK.
	AckWait time.Duration
	// MaxDeliver configures how many times JetStream redelivers a message before stopping.
	MaxDeliver int
	// NakBackoff optionally delays JetStream callback-failure redelivery by
	// delivery number. The last delay repeats. Empty keeps immediate Nak.
	NakBackoff []time.Duration
}
