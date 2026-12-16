package main

import (
	"fmt"
	"os"

	"xxgkami/backend/internal/config"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/store"
)

// reconcile verifies wallet snapshots against the immutable wallet ledger.
// Exit code 0 means consistent; 1 means differences were found; 2 means the
// check itself failed.
func main() {
	cfg := config.Load()
	// Reconciliation must never mutate the database being audited.
	cfg.RunMigrations = false
	cfg.Seed = false
	db, err := store.Init(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile: open database: %v\n", err)
		os.Exit(2)
	}
	result, err := service.ReconcileWallets(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile: %v\n", err)
		os.Exit(2)
	}
	if len(result.Issues) == 0 {
		fmt.Printf("wallet reconciliation OK: %d wallets checked\n", result.WalletsChecked)
		return
	}
	fmt.Printf("wallet reconciliation FAILED: %d wallets checked, %d issues\n", result.WalletsChecked, len(result.Issues))
	for _, issue := range result.Issues {
		lastAfter := "n/a"
		if issue.LastBalanceAfterCents != nil {
			lastAfter = fmt.Sprintf("%d", *issue.LastBalanceAfterCents)
		}
		fmt.Printf("user=%d reason=%s walletBalanceCents=%d ledgerSumCents=%d lastBalanceAfterCents=%s\n",
			issue.UserID, issue.Reason, issue.WalletBalanceCents, issue.LedgerBalanceCents, lastAfter)
	}
	os.Exit(1)
}
