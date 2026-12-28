package intrinsic

import (
	"context"
	"github.com/stackql-labs/omnisdk/pkg/omnisdk"
)

func testCall(ctx context.Context) omnisdk.ClientContext {
	if ctx == nil {
		ctx = context.Background()
	}
	c, err := testCallFactory.NewCall(ctx, omnisdk.CallBinding{Subject: "test", Tenant: "test", Issuer: "test", Method: "test", PolicyRevision: "test", BindingRevision: "test"})
	if err != nil {
		panic(err)
	}
	return c
}
func (c *stagingTestCtx) GetExecutionContext() context.Context { return testCall(nil) }

var testCallFactory = omnisdk.NewClientContextFactory(omnisdk.ClientOptions{TrustedLocal: true})
