package service

import (
	"errors"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
)

// WalletReconcileIssue describes one inconsistency found by ReconcileWallets.
type WalletReconcileIssue struct {
	UserID                uint   `json:"userId"`
	Reason                string `json:"reason"`
	WalletBalanceCents    int64  `json:"walletBalanceCents"`
	LedgerBalanceCents    int64  `json:"ledgerBalanceCents"`
	LastBalanceAfterCents *int64 `json:"lastBalanceAfterCents,omitempty"`
}

// WalletReconcileResult is the full result of a reconciliation pass.
type WalletReconcileResult struct {
	WalletsChecked int                    `json:"walletsChecked"`
	WalletsOK      int                    `json:"walletsOk"`
	Issues         []WalletReconcileIssue `json:"issues"`
}

// ReconcileWallets verifies that every wallet snapshot agrees with its
// immutable ledger:
//   - the latest ledger row's balance_after_cents equals the wallet balance;
//   - the sum of all ledger amount_cents equals the wallet balance;
//   - the wallet balance is never negative;
//   - every ledger user has a wallet row.
//
// It is intentionally read-only and safe to run against a live database.
func ReconcileWallets(db *gorm.DB) (*WalletReconcileResult, error) {
	result := &WalletReconcileResult{}
	var wallets []model.UserWallet
	if err := db.Order("user_id ASC").Find(&wallets).Error; err != nil {
		return nil, err
	}
	for _, wallet := range wallets {
		result.WalletsChecked++
		walletOK := true

		var last model.WalletTransaction
		lastErr := db.Where("user_id = ?", wallet.UserID).Order("id DESC").First(&last).Error
		hasLedger := lastErr == nil
		if lastErr != nil && !errors.Is(lastErr, gorm.ErrRecordNotFound) {
			return nil, lastErr
		}

		var ledgerSum int64
		if err := db.Model(&model.WalletTransaction{}).
			Select("COALESCE(SUM(amount_cents), 0)").
			Where("user_id = ?", wallet.UserID).
			Scan(&ledgerSum).Error; err != nil {
			return nil, err
		}

		if wallet.BalanceCents < 0 {
			walletOK = false
			result.Issues = append(result.Issues, WalletReconcileIssue{
				UserID: wallet.UserID, Reason: "wallet_balance_negative",
				WalletBalanceCents: wallet.BalanceCents, LedgerBalanceCents: ledgerSum,
			})
		}
		if hasLedger {
			lastAfter := last.BalanceAfterCents
			if lastAfter != wallet.BalanceCents {
				walletOK = false
				result.Issues = append(result.Issues, WalletReconcileIssue{
					UserID: wallet.UserID, Reason: "latest_ledger_mismatch",
					WalletBalanceCents: wallet.BalanceCents, LedgerBalanceCents: ledgerSum,
					LastBalanceAfterCents: &lastAfter,
				})
			}
		} else if wallet.BalanceCents != 0 {
			walletOK = false
			result.Issues = append(result.Issues, WalletReconcileIssue{
				UserID: wallet.UserID, Reason: "wallet_without_ledger",
				WalletBalanceCents: wallet.BalanceCents, LedgerBalanceCents: 0,
			})
		}
		if ledgerSum != wallet.BalanceCents {
			walletOK = false
			result.Issues = append(result.Issues, WalletReconcileIssue{
				UserID: wallet.UserID, Reason: "ledger_sum_mismatch",
				WalletBalanceCents: wallet.BalanceCents, LedgerBalanceCents: ledgerSum,
			})
		}
		if walletOK {
			result.WalletsOK++
		}
	}

	var orphanUserIDs []uint
	if err := db.Model(&model.WalletTransaction{}).
		Distinct("user_id").
		Where("user_id NOT IN (?)", db.Model(&model.UserWallet{}).Select("user_id")).
		Pluck("user_id", &orphanUserIDs).Error; err != nil {
		return nil, err
	}
	for _, userID := range orphanUserIDs {
		result.Issues = append(result.Issues, WalletReconcileIssue{
			UserID: userID, Reason: "ledger_without_wallet",
		})
	}
	return result, nil
}
