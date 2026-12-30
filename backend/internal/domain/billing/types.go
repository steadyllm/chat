package billing

import (
	"strings"
	"time"
)

const (
	// DefaultOverdraftLimitUSD is how far below 0 a wallet may go when a call costs more than was reserved.
	DefaultOverdraftLimitUSD = 1.0
	// MaxOverdraftLimitUSD bounds the configurable limit.
	MaxOverdraftLimitUSD = 1000.0

	// PricingModeToken 表示按 token 用量计费。
	PricingModeToken = "token"
	// PricingModeCall 表示按调用次数计费。
	PricingModeCall = "call"
	// PricingModeDuration 表示按生成秒数计费。
	PricingModeDuration = "duration"
	// PricingModeTiered 表示按 token 阶梯计费。
	PricingModeTiered = "tiered"

	// 空的 cache-write 计价基准保留旧版按协议区分的费率。
	CacheWritePriceBasisDirect = "direct"
	// CacheWritePriceBasisAnthropic5m 已包含 5m 溢价；原生 1h 的费用为该费率的 8/5。
	CacheWritePriceBasisAnthropic5m = "anthropic_5m"

	// IntervalMonth 表示按月计费。
	IntervalMonth = "month"
	// IntervalYear 表示按年计费。
	IntervalYear = "year"
	// IntervalLifetime 表示永久价格。
	IntervalLifetime = "lifetime"
)

// NormalizePricingMode 将计费方式规范化为领域默认值。
func NormalizePricingMode(value string) string {
	switch strings.TrimSpace(value) {
	case PricingModeCall:
		return PricingModeCall
	case PricingModeDuration:
		return PricingModeDuration
	case PricingModeTiered:
		return PricingModeTiered
	default:
		return PricingModeToken
	}
}

// NormalizeInterval 将订阅周期规范化为领域默认值。
func NormalizeInterval(value string) string {
	switch strings.TrimSpace(value) {
	case IntervalYear:
		return IntervalYear
	case IntervalLifetime:
		return IntervalLifetime
	default:
		return IntervalMonth
	}
}

// Plan 表示订阅套餐。
type Plan struct {
	ID                  uint
	Code                string
	Name                string
	Description         string
	FeatureJSON         string
	PeriodCreditNanousd int64
	QuotaPolicyJSON     string
	SortOrder           int
	IsActive            bool
	PermissionGroupID   *uint
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// SubscriptionPriceChange is a guarded update to the default public price.
type SubscriptionPriceChange struct {
	PlanID, PriceID            uint
	Interval, Currency         string
	ExpectedCents, AmountCents int64
}

// Price 表示套餐价格版本。
type Price struct {
	ID               uint
	PlanID           uint
	Code             string
	BillingInterval  string
	Currency         string
	AmountCents      int64
	IsActive         bool
	IsDefault        bool
	ExternalPriceRef string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Subscription 表示用户订阅。
type Subscription struct {
	ID                   uint
	UserID               uint
	PlanID               uint
	PriceID              uint
	Status               string
	StartAt              time.Time
	CurrentPeriodStartAt time.Time
	CurrentPeriodEndAt   *time.Time
	CancelAtPeriodEnd    bool
	CanceledAt           *time.Time
	AutoRenew            bool
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

const (
	// PaymentProviderStripe 表示 Stripe 支付。
	PaymentProviderStripe = "stripe"
	// PaymentProviderEPay 表示易支付。
	PaymentProviderEPay = "epay"

	// PaymentStatusPending 表示支付待完成。
	PaymentStatusPending = "pending"
	// PaymentStatusPaid 表示支付已完成。
	PaymentStatusPaid = "paid"
	// PaymentStatusFailed 表示支付失败。
	PaymentStatusFailed = "failed"
	// PaymentStatusExpired 表示支付单已过期。
	PaymentStatusExpired = "expired"

	// PaymentOrderTypeSubscription 表示订阅套餐支付单。
	PaymentOrderTypeSubscription = "subscription"
	// PaymentOrderTypeTopUp 表示按量余额充值支付单。
	PaymentOrderTypeTopUp = "topup"

	// BalanceTransactionTypeTopUp 表示充值入账。
	BalanceTransactionTypeTopUp = "topup"
	// BalanceTransactionTypeUsage 表示按量扣费。
	BalanceTransactionTypeUsage = "usage_debit"
	// BalanceTransactionTypeUsageReserve 表示旧版按量调用前预扣流水，仅用于识别历史记录。
	BalanceTransactionTypeUsageReserve = "usage_reserve"
	// BalanceTransactionTypeUsageRefund 表示旧版预扣退回流水，仅用于识别历史记录。
	BalanceTransactionTypeUsageRefund = "usage_refund"
	// BalanceTransactionTypeAdminSet 表示管理员设置余额。
	BalanceTransactionTypeAdminSet = "admin_set"
	// BalanceTransactionTypeRedemption 表示兑换码入账。
	BalanceTransactionTypeRedemption = "redemption"
	// BalanceTransactionTypeExternalRefund 表示外部订单（如应用商店退款）收回的充值。
	BalanceTransactionTypeExternalRefund = "external_refund"

	// UsageReservationStatusActive 表示用量预算仍被当前请求占用。
	UsageReservationStatusActive = "active"
	// UsageReservationStatusSettled 表示用量预算已经完成真实账单结算。
	UsageReservationStatusSettled = "settled"
	// UsageReservationStatusReleased 表示请求未产生账单，预算已经释放。
	UsageReservationStatusReleased = "released"
	// UsageReservationStatusReconciliation 表示上游已产生费用，但账单需要后台核对。
	UsageReservationStatusReconciliation = "reconciliation"
	// UsageReservationMaxActivePerUser 限制单个用户同时占用的付费调用预算数量。
	UsageReservationMaxActivePerUser = 5
)

// PaymentOrder 表示一次支付单。
type PaymentOrder struct {
	ID                 uint
	OrderNo            string
	OrderType          string
	UserID             uint
	PlanID             uint
	PriceID            uint
	Provider           string
	Status             string
	BaseCurrency       string
	BaseAmountCents    int64
	PayCurrency        string
	PayAmountCents     int64
	FXRate             string
	CreditNanousd      int64
	BillingInterval    string
	Cycles             int
	ExternalPaymentID  string
	ExternalCheckoutID string
	CheckoutURL        string
	PaidAt             *time.Time
	ExpiredAt          *time.Time
	SnapshotJSON       string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// BillingAccount 表示用户按量计费账户。
type BillingAccount struct {
	ID             uint
	UserID         uint
	Currency       string
	BalanceNanousd int64
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// BalanceTransaction 表示余额变动流水。
type BalanceTransaction struct {
	ID                  uint
	AccountID           uint
	UserID              uint
	Type                string
	AmountNanousd       int64
	BalanceAfterNanousd int64
	RefType             string
	RefID               uint
	RefNo               string
	Description         string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

const (
	// RedemptionCodeModeUsage 表示按量余额兑换码。
	RedemptionCodeModeUsage = "usage"
	// RedemptionCodeModePeriod 表示订阅套餐兑换码。
	RedemptionCodeModePeriod = "period"

	// RedemptionRewardTypeBalance 表示奖励按量余额。
	RedemptionRewardTypeBalance = "balance"
	// RedemptionRewardTypeSubscription 表示奖励订阅套餐。
	RedemptionRewardTypeSubscription = "subscription"

	// RedemptionCodeStatusActive 表示兑换码启用。
	RedemptionCodeStatusActive = "active"
	// RedemptionCodeStatusInactive 表示兑换码停用。
	RedemptionCodeStatusInactive = "inactive"
	// RedemptionCodeStatusDeleted 表示兑换码已删除，保留历史兑换审计。
	RedemptionCodeStatusDeleted = "deleted"
)

// RedemptionCode 表示一组可兑换的计费权益码。
type RedemptionCode struct {
	ID              uint
	CodeHash        string
	CodeEncrypted   string
	CodeHint        string
	Mode            string
	RewardType      string
	CreditNanousd   int64
	PlanID          uint
	DurationDays    int
	MaxRedemptions  *int
	PerUserLimit    int
	RedeemedCount   int
	Status          string
	ExpiresAt       *time.Time
	Description     string
	CreatedByUserID uint
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Redemption 表示用户的一次兑换记录。
type Redemption struct {
	ID                   uint
	CodeID               uint
	UserID               uint
	Mode                 string
	RewardType           string
	CreditNanousd        int64
	PlanID               uint
	SubscriptionID       uint
	BalanceTransactionID uint
	RefNo                string
	SnapshotJSON         string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// UsageBalanceReservationRequest 描述调用前需要原子预留的风险预算。
type UsageBalanceReservationRequest struct {
	FreePlan            bool
	QuotaPolicyJSON     string
	UserID              uint
	RefNo               string
	Mode                string
	RequestedNanousd    int64
	PeriodStartAt       *time.Time
	PeriodEndAt         *time.Time
	PeriodCreditNanousd int64
}

// UsageBalanceReservation 表示一次模型调用的持久化预算预留。
type UsageBalanceReservation struct {
	ID                  uint
	UserID              uint
	RefNo               string
	Mode                string
	BalanceNanousd      int64
	PeriodCreditNanousd int64
	PeriodLimitNanousd  int64
	PeriodStartAt       *time.Time
	PeriodEndAt         *time.Time
	Status              string
	UsageLedgerID       uint
	ExpiresAt           time.Time
	SettledAt           *time.Time
	ReleasedAt          *time.Time
	ReconciliationAt    *time.Time
	FailureCode         string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// HeldNanousd is the whole budget held: subscription credit plus wallet.
func (r *UsageBalanceReservation) HeldNanousd() int64 {
	return r.PeriodCreditNanousd + r.BalanceNanousd
}

// UsageAuthorization 表示一次上游调用在请求开始时确定的计费策略与可选预算预留。
// RefNo 是本次调用的幂等编号：有预留时与预留编号一致，无预留（self 模式、免费模型）时
// 仍作为账本的运行级幂等键，保证结算重试不会重复入账。
type UsageAuthorization struct {
	// Request-local estimates; only the generation loop updates these.
	EstimatedModelNanousd int64
	EstimatedInputTokens  int64
	PeriodOutputLimit     int64
	PaidServiceNanousd    int64
	Mode                  string
	RefNo                 string
	Reservation           *UsageBalanceReservation
}

// HasPeriodReservation reports whether the request is billed against a subscription.
func (a *UsageAuthorization) HasPeriodReservation() bool {
	return a != nil && a.Reservation != nil && a.Reservation.Mode == "period"
}

// ModelPricing 表示平台模型名对应的统一计费单价。
type ModelPricing struct {
	ID                          uint
	PlatformModelName           string
	Currency                    string
	IsFree                      bool
	PricingMode                 string
	InputNanousdPerMTokens      int64
	CacheReadNanousdPerMTokens  int64
	CacheWriteNanousdPerMTokens int64
	CacheWritePriceBasis        string
	OutputNanousdPerMTokens     int64
	CallNanousdPerCall          int64
	DurationNanousdPerSecond    int64
	TieredPricingJSON           string
	// SchedulePricingJSON 是时段倍率配置（峰谷计费），与计费模式正交；空或 {} 表示不启用。
	SchedulePricingJSON string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// UsageLedger 表示用量账本。
type UsageLedger struct {
	ID     uint
	UserID uint
	// RefNo 是运行级幂等键（与计费授权编号一致），同一用户下非空值唯一；为空的账本不参与幂等。
	RefNo              string
	ConversationID     uint
	ProviderProtocol   string
	UpstreamName       string
	PlatformModelName  string
	RoutedBindingCode  string
	UpstreamModelName  string
	IsFreeModel        bool
	BillingAt          time.Time
	UsageDate          time.Time
	InputTokens        int64
	CacheReadTokens    int64
	CacheWriteTokens   int64
	CacheWrite5mTokens int64
	CacheWrite1hTokens int64
	OutputTokens       int64
	ReasoningTokens    int64
	CallCount          int64
	DurationSeconds    int64
	LatencyMS          int64
	UsageSpeed         string
	ServiceTier        string
	BilledCurrency     string
	BilledNanousd      int64
	// BalanceChargedNanousd is the part of BilledNanousd paid by the wallet.
	BalanceChargedNanousd int64
	// OverdraftNanousd is the part of the charge that took the wallet below 0.
	OverdraftNanousd int64
	// UncollectedNanousd is usage beyond the overdraft limit; nobody paid it.
	UncollectedNanousd  int64
	BalanceAfterNanousd *int64
	PricingSnapshotJSON string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// UsageServiceItem 表示一次基础服务计费明细。
type UsageServiceItem struct {
	ServiceCode                   string
	ServiceName                   string
	PlatformModelName             string
	ProviderProtocol              string
	CacheTimeout                  string
	RequestSpeed                  string
	UsageSpeed                    string
	BillingSpeed                  string
	RequestServiceTier            string
	UsageServiceTier              string
	BillingServiceTier            string
	FastMode                      bool
	RateMultiplier                float64
	PricingMode                   string
	InputTokens                   int64
	CacheReadTokens               int64
	CacheWriteTokens              int64
	CacheWrite5mTokens            int64
	CacheWrite1hTokens            int64
	OutputTokens                  int64
	ReasoningTokens               int64
	CallCount                     int64
	DurationSeconds               int64
	InputNanousdPerMTokens        int64
	CacheReadNanousdPerMTokens    int64
	CacheWriteNanousdPerMTokens   int64
	CacheWrite5mNanousdPerMTokens int64
	CacheWrite1hNanousdPerMTokens int64
	OutputNanousdPerMTokens       int64
	CallNanousdPerCall            int64
	DurationNanousdPerSecond      int64
	InputBilledNanousd            int64
	CacheReadBilledNanousd        int64
	CacheWriteBilledNanousd       int64
	CacheWrite5mBilledNanousd     int64
	CacheWrite1hBilledNanousd     int64
	OutputBilledNanousd           int64
	CallBilledNanousd             int64
	DurationBilledNanousd         int64
	BilledNanousd                 int64
	// SchedulePeriodName / ScheduleRatePercent 记录本次命中的时段倍率；未命中为空 / 0。
	SchedulePeriodName  string
	ScheduleRatePercent int
	TieredFromTokens    int64
	TieredUpToTokens    *int64
}

// UsageMonthlySummary 表示用户月度用量聚合。
type UsageMonthlySummary struct {
	MonthStartAt     time.Time
	RecordCount      int64
	InputTokens      int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	CallCount        int64
	DurationSeconds  int64
	AvgLatencyMS     int64
	BilledNanousd    int64
}

// UsageDailySummary 表示用户每日用量聚合。
type UsageDailySummary struct {
	UsageDate        time.Time
	RecordCount      int64
	InputTokens      int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	CallCount        int64
	DurationSeconds  int64
	AvgLatencyMS     int64
	BilledNanousd    int64
	Models           []UsageDailyModelSummary
}

// UsageDailyModelSummary 表示用户每日模型维度用量聚合。
type UsageDailyModelSummary struct {
	PlatformModelName string
	RecordCount       int64
	InputTokens       int64
	CacheReadTokens   int64
	CacheWriteTokens  int64
	OutputTokens      int64
	ReasoningTokens   int64
	CallCount         int64
	DurationSeconds   int64
	AvgLatencyMS      int64
	BilledNanousd     int64
}

// UsageStatisticsMetrics 表示一组聚合后的用量指标。
type UsageStatisticsMetrics struct {
	RecordCount      int64
	InputTokens      int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	CallCount        int64
	AvgLatencyMS     int64
	BilledNanousd    int64
}

// UsageStatisticsTrendPoint 表示一个按日或按月聚合的趋势点。
type UsageStatisticsTrendPoint struct {
	PeriodStart time.Time
	Metrics     UsageStatisticsMetrics
}

// UsageStatisticsModelRank 表示平台模型的用量排名项。
type UsageStatisticsModelRank struct {
	PlatformModelName string
	Metrics           UsageStatisticsMetrics
	Trend             []UsageStatisticsTrendPoint
}

// UsageStatisticsUserRank 表示用户的用量排名项。
type UsageStatisticsUserRank struct {
	UserID  uint
	Metrics UsageStatisticsMetrics
	Trend   []UsageStatisticsTrendPoint
}

// UsageStatistics 表示管理员仪表盘使用的全局用量聚合。
type UsageStatistics struct {
	Granularity string
	Totals      UsageStatisticsMetrics
	Trend       []UsageStatisticsTrendPoint
	TopModels   []UsageStatisticsModelRank
	TopUsers    []UsageStatisticsUserRank
	Overage     UsageOverageStatistics
}

// UsageOverageStatistics summarizes usage beyond quota and balance.
type UsageOverageStatistics struct {
	UsageOverageMetrics
	// Current balances of the whole site, regardless of filters.
	NegativeBalanceUsers   int64
	NegativeBalanceNanousd int64
	Users                  []UsageOverageUser
}

// UsageOverageMetrics aggregates the overage of a set of calls.
type UsageOverageMetrics struct {
	CallCount          int64
	OverdraftNanousd   int64
	UncollectedNanousd int64
	MaxNanousd         int64
}

// UsageOverageUser is one user's overage together with their current balance.
type UsageOverageUser struct {
	UserID uint
	UsageOverageMetrics
	BalanceNanousd int64
}
