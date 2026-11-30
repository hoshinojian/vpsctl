package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"text/tabwriter"

	"github.com/hoshinojian/vpsctl/internal/fleet"
)

// runList 处理 regions/sizes/images/keys 四个查询子命令，
// 按账号分节输出人类可读表格。
func runList(kind string, args []string) error {
	fs := flag.NewFlagSet(kind, flag.ExitOnError)
	accounts := fs.String("accounts", "", "账号配置路径（默认 ~/.config/vpsctl/accounts.json，或 $VPSCTL_ACCOUNTS）")
	only := fs.String("only", "", "逗号分隔的账号名：只查询指定账号（默认全部账号）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, _, err := loadAccounts(*accounts)
	if err != nil {
		return err
	}
	clients, err := buildClients(cfg)
	if err != nil {
		return err
	}
	clients, err = fleet.SelectClients(clients, splitCSV(*only))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	// 凭据相同的账号条目只列靠前的那条：同一朵云账号的可选值是同一份，不必分节重复
	for i, ac := range fleet.ListingClients(clients) {
		if i > 0 {
			fmt.Fprintln(tw)
		}
		fmt.Fprintf(tw, "== %s (%s) ==\n", ac.Name, ac.ProviderName)
		switch kind {
		case "regions":
			items, err := ac.Provider.Regions(ctx)
			if err != nil {
				return fmt.Errorf("账号 %s: %w", ac.Name, err)
			}
			fmt.Fprintln(tw, "SLUG\t名称")
			for _, it := range items {
				fmt.Fprintf(tw, "%s\t%s\n", it.Slug, it.Name)
			}
		case "sizes":
			items, err := ac.Provider.Sizes(ctx)
			if err != nil {
				return fmt.Errorf("账号 %s: %w", ac.Name, err)
			}
			fmt.Fprintln(tw, "SLUG\tvCPU\t内存MB\t磁盘GB\t月费")
			for _, it := range items {
				// 磁盘与月费不是每家提供商都有（机型与盘解耦、无批量询价），缺省打 —
				disk, cost := "—", "—"
				if it.DiskGB > 0 {
					disk = strconv.Itoa(it.DiskGB)
				}
				if it.PriceMonthly > 0 {
					cost = fmt.Sprintf("%.2f %s", it.PriceMonthly, currencyOf(it.Currency))
				}
				fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\n", it.Slug, it.VCPUs, it.MemoryMB, disk, cost)
			}
		case "images":
			items, err := ac.Provider.Images(ctx)
			if err != nil {
				return fmt.Errorf("账号 %s: %w", ac.Name, err)
			}
			fmt.Fprintln(tw, "SLUG\t发行版\t名称")
			for _, it := range items {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", it.Slug, it.Distribution, it.Name)
			}
		case "keys":
			items, err := ac.Provider.SSHKeys(ctx)
			if err != nil {
				return fmt.Errorf("账号 %s: %w", ac.Name, err)
			}
			fmt.Fprintln(tw, "ID\t名称\t指纹")
			for _, it := range items {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", it.ID, it.Name, it.Fingerprint)
			}
		}
		tw.Flush()
	}
	return nil
}

// currencyOf 把币种字段归一成 ISO 代码：空视为 USD（DO 的旧字段不带币种）。
func currencyOf(c string) string {
	if c == "" {
		return "USD"
	}
	return c
}
