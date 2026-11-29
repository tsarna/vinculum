package rabbitmq

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rmqclient "github.com/tsarna/vinculum-rabbitmq/client"
	cfg "github.com/tsarna/vinculum/config"
	"go.uber.org/zap"
)

const rmqCloseTimeout = `
client "rabbitmq" "broker" {
  brokers       = ["amqp://127.0.0.1:1/"]
  close_timeout = %s
}
`

func TestCloseTimeoutDefaultsToTheLibrarys(t *testing.T) {
	c, _ := buildRMQ(t, `
client "rabbitmq" "broker" {
  brokers = ["amqp://127.0.0.1:1/"]
}
`)
	assert.Equal(t, rmqclient.DefaultCloseTimeout, c.clientCfg.CloseTimeout)
}

func TestCloseTimeoutReachesTheClient(t *testing.T) {
	c, _ := buildRMQ(t, fmt.Sprintf(rmqCloseTimeout, `"3s"`))
	assert.Equal(t, 3*time.Second, c.clientCfg.CloseTimeout)
}

func TestCloseTimeoutMustBePositive(t *testing.T) {
	for _, v := range []string{`"0s"`, `"-1s"`} {
		_, diags := cfg.NewConfig().WithSources([]byte(fmt.Sprintf(rmqCloseTimeout, v))).WithLogger(zap.NewNop()).Build()
		require.True(t, diags.HasErrors(), v)
		assert.Contains(t, diags.Error(), "must be positive", v)
	}
}
