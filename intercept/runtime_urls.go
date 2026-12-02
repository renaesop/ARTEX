package intercept

import (
	"context"
	"fmt"
	"github.com/Autumn-27/artex/db"
	"strings"
)

// Connection approval cannot inspect paths inside TLS. Preserve explicit URL
// block rules on declared command URLs, without creating approval targets from
// script text, headers, versions or payloads. This is only an additional deny;
// destination authorization is performed by the proxy at the actual connection.
func GateRuntimeToolURLs(ctx context.Context, tool string, input []byte) TargetResult {
	return gateRuntimeURLs(ctx, tool, input, extractDeclared(tool, input).urls)
}
func GateRuntimeCommandURLs(ctx context.Context, tool string, commands ...string) TargetResult {
	var list targetList
	for _, command := range commands {
		list.scan(command)
	}
	return gateRuntimeURLs(ctx, tool, renderedInput("command", strings.Join(commands, "\n")), list.urls)
}
func gateRuntimeURLs(ctx context.Context, tool string, input []byte, urls []string) TargetResult {
	scope, on := renderedScope(ctx)
	if !on || len(urls) == 0 {
		return TargetResult{}
	}
	if scope.Interceptor == nil {
		return TargetResult{Code: TargetGateUnavailable, Reason: "target gate unavailable"}
	}
	i := scope.Interceptor
	ref, err := scope.ref()
	if err != nil {
		return TargetResult{Code: TargetGateUnavailable, Reason: err.Error()}
	}
	rules, err := i.targets.BlockRules(ref)
	if err != nil {
		return TargetResult{Code: TargetGateUnavailable, Reason: "URL block rules unavailable"}
	}
	if rule, u, hit := db.MatchAssetInterceptRules(rules, nil, nil, urls); hit {
		target, _ := NormalizeTarget(u)
		c := &targetCheck{i: i, ctx: WithCall(ctx, tool, input), scope: scope, ref: ref, tool: tool, input: input}
		_, res := c.block(TargetRuleBlocked, "rule_blocked", &checkedTarget{Target: target}, fmt.Sprintf("URL %s is blocked by an asset rule. %s", u, rule.Reason()))
		return res
	}
	return TargetResult{}
}
