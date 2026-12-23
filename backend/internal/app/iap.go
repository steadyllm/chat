package app

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/payment/storeiap"
	sharedsecurity "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/security"
	billinghttp "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/billing"
)

// newIAPHandler builds in-app purchases for the mobile store builds from the
// environment (docs/steady-mobile.zh-CN.md). Nothing is registered unless
// IAP_PRODUCTS names at least one product.
//
//	IAP_PRODUCTS                      JSON product catalog (billing.ParseIAPProducts)
//	IAP_ACCOUNT_TOKEN_SECRET          64 hex characters, signs purchase account tokens; never rotate it
//	IAP_APPLE_BUNDLE_ID               iOS bundle id; enables App Store purchases
//	IAP_APPLE_ALLOW_SANDBOX           "true" grants sandbox transactions to every user (default: only IAP_TEST_USER_IDS)
//	IAP_GOOGLE_PACKAGE_NAME           Android application id; enables Google Play purchases
//	IAP_GOOGLE_SERVICE_ACCOUNT_JSON   service account JSON key with access to the Play Developer API
//	IAP_GOOGLE_SERVICE_ACCOUNT_FILE   or a path to that key file
//	IAP_GOOGLE_ALLOW_TEST             "true" grants license-tester purchases to every user (default: only IAP_TEST_USER_IDS)
//	IAP_TEST_USER_IDS                 comma-separated Chat user ids that may receive sandbox and test purchases
//	                                  (the App Review demo account, internal testers)
//	IAP_GOOGLE_NOTIFICATION_TOKEN     shared token in the Pub/Sub push URL (?token=)
func newIAPHandler(cfg config.Config, fulfiller *billing.IntegrationService, plans *billing.Service, log *zap.Logger) (*billinghttp.IAPHandler, error) {
	products, err := billing.ParseIAPProducts(os.Getenv("IAP_PRODUCTS"))
	if err != nil {
		return nil, err
	}
	if len(products) == 0 {
		return nil, nil
	}
	secret, err := hex.DecodeString(strings.TrimSpace(os.Getenv("IAP_ACCOUNT_TOKEN_SECRET")))
	if err != nil || len(secret) != 32 {
		return nil, errors.New("IAP_ACCOUNT_TOKEN_SECRET must be 64 hex characters when IAP_PRODUCTS is set")
	}
	iapCfg := billing.IAPConfig{
		Products:           products,
		AccountTokenSecret: secret,
		AppleBundleID:      strings.TrimSpace(os.Getenv("IAP_APPLE_BUNDLE_ID")),
		AllowAppleSandbox:  strings.EqualFold(strings.TrimSpace(os.Getenv("IAP_APPLE_ALLOW_SANDBOX")), "true"),
		AllowGoogleTest:    strings.EqualFold(strings.TrimSpace(os.Getenv("IAP_GOOGLE_ALLOW_TEST")), "true"),
	}
	testUsers, err := parseIAPTestUserIDs(os.Getenv("IAP_TEST_USER_IDS"))
	if err != nil {
		return nil, err
	}
	iapCfg.TestUserIDs = testUsers
	if iapCfg.AppleBundleID != "" {
		verifier, verifierErr := storeiap.NewAppleVerifier()
		if verifierErr != nil {
			return nil, verifierErr
		}
		iapCfg.Apple = verifier
	}
	if packageName := strings.TrimSpace(os.Getenv("IAP_GOOGLE_PACKAGE_NAME")); packageName != "" {
		raw := []byte(strings.TrimSpace(os.Getenv("IAP_GOOGLE_SERVICE_ACCOUNT_JSON")))
		if keyFile := strings.TrimSpace(os.Getenv("IAP_GOOGLE_SERVICE_ACCOUNT_FILE")); len(raw) == 0 && keyFile != "" {
			var readErr error
			if raw, readErr = os.ReadFile(keyFile); readErr != nil {
				return nil, fmt.Errorf("read IAP_GOOGLE_SERVICE_ACCOUNT_FILE: %w", readErr)
			}
		}
		if len(raw) == 0 {
			return nil, errors.New("IAP_GOOGLE_SERVICE_ACCOUNT_JSON or IAP_GOOGLE_SERVICE_ACCOUNT_FILE is required with IAP_GOOGLE_PACKAGE_NAME")
		}
		account, parseErr := storeiap.ParseGoogleServiceAccount(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		httpClient := sharedsecurity.NewOutboundHTTPClient(cfg.StrictOutboundPolicy(), storeiap.GoogleRequestTimeout)
		iapCfg.Google = storeiap.NewGoogleClient(packageName, account, httpClient)
	}
	if iapCfg.Apple == nil && iapCfg.Google == nil {
		return nil, errors.New("IAP_PRODUCTS is set but neither IAP_APPLE_BUNDLE_ID nor IAP_GOOGLE_PACKAGE_NAME is")
	}
	service := billing.NewIAPService(iapCfg, fulfiller)
	log.Info("in-app purchases enabled", zap.Int("products", len(products)),
		zap.Bool("apple", iapCfg.Apple != nil), zap.Bool("google", iapCfg.Google != nil))
	return billinghttp.NewIAPHandler(service, plans, os.Getenv("IAP_GOOGLE_NOTIFICATION_TOKEN"), log), nil
}

// parseIAPTestUserIDs reads IAP_TEST_USER_IDS ("12, 34").
func parseIAPTestUserIDs(raw string) (map[uint]bool, error) {
	ids := map[uint]bool{}
	for _, field := range strings.Split(raw, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		id, err := strconv.ParseUint(field, 10, 32)
		if err != nil || id == 0 {
			return nil, fmt.Errorf("IAP_TEST_USER_IDS: %q is not a user id", field)
		}
		ids[uint(id)] = true
	}
	return ids, nil
}
