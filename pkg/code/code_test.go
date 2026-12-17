package code

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCode_Immutability_And_Methods(t *testing.T) {
	// 临时注册一个错误码用于测试，避免和 common 里的冲突
	codeVal := 999901
	msgZh := "测试错误"
	msgEn := "Test Error"

	zh_cn_messages[codeVal] = msgZh
	en_messages[codeVal] = msgEn

	c := NewError(codeVal)
	assert.Equal(t, codeVal, c.Code())
	assert.False(t, c.Status())
	// Default language logic depends on getLang config, let's just make sure Msg() won't panic
	assert.NotEmpty(t, c.Msg())

	// Test Immutability
	cWithData := c.WithData(map[string]string{"foo": "bar"})
	assert.NotEqual(t, fmt.Sprintf("%p", c), fmt.Sprintf("%p", cWithData))
	assert.False(t, c.HaveData())
	assert.True(t, cWithData.HaveData())
	assert.Equal(t, map[string]string{"foo": "bar"}, cWithData.Data())

	cWithVault := c.WithVault("test-vault")
	assert.NotEqual(t, fmt.Sprintf("%p", c), fmt.Sprintf("%p", cWithVault))
	assert.False(t, c.HaveVault())
	assert.True(t, cWithVault.HaveVault())
	assert.Equal(t, "test-vault", cWithVault.Vault())

	cWithDetails := c.WithDetails("detail1", "detail2")
	assert.NotEqual(t, fmt.Sprintf("%p", c), fmt.Sprintf("%p", cWithDetails))
	assert.False(t, c.HaveDetails())
	assert.True(t, cWithDetails.HaveDetails())
	assert.Equal(t, []string{"detail1", "detail2"}, cWithDetails.Details())

	cWithContext := c.WithContext("test-context")
	assert.NotEqual(t, fmt.Sprintf("%p", c), fmt.Sprintf("%p", cWithContext))
	assert.False(t, c.HaveContext())
	assert.True(t, cWithContext.HaveContext())
	assert.Equal(t, "test-context", cWithContext.Context())

	cWithPageIndex := c.WithPageIndex(3)
	assert.NotEqual(t, fmt.Sprintf("%p", c), fmt.Sprintf("%p", cWithPageIndex))
	assert.False(t, c.HavePageIndex())
	assert.True(t, cWithPageIndex.HavePageIndex())
	assert.Equal(t, 3, cWithPageIndex.PageIndex())

	// WithPageIndex must not drop fields set by earlier With* calls in the chain (regression
	// guard for the immutable-copy pattern used by every With* method)
	// WithPageIndex 不应丢失链式调用中先前 With* 设置的字段（不可变拷贝模式的回归保护）
	cChained := c.WithContext("test-context").WithVault("test-vault").WithPageIndex(5)
	assert.True(t, cChained.HaveContext())
	assert.Equal(t, "test-context", cChained.Context())
	assert.True(t, cChained.HaveVault())
	assert.Equal(t, "test-vault", cChained.Vault())
	assert.True(t, cChained.HavePageIndex())
	assert.Equal(t, 5, cChained.PageIndex())
}

func TestNewError_DuplicatePanic(t *testing.T) {
	// 期望注册重复的错误码时触发 panic
	codeVal := 999902
	zh_cn_messages[codeVal] = "测试崩溃"
	en_messages[codeVal] = "Test Panic"

	NewError(codeVal) // 第一次注册成功
	assert.Panics(t, func() {
		NewError(codeVal) // 第二次注册失败并 Panic
	})
}

func TestNewSuss(t *testing.T) {
	codeVal := 999903
	zh_cn_messages[codeVal] = "测试成功"
	en_messages[codeVal] = "Test Success"

	s := NewSuss(codeVal)
	assert.Equal(t, codeVal, s.Code())
	assert.True(t, s.Status())
	assert.NotEmpty(t, s.Msg())

	assert.Panics(t, func() {
		NewSuss(codeVal) // duplicate suss code
	})
}

// 530 同时用于条件写入被拒与实时同步冲突，文案不得承诺一定生成冲突副本。
// Code 530 also covers rejected conditional writes, which create no copy, so the
// message must not promise one.
func TestSyncConflictMessageNoCopyPromise(t *testing.T) {
	assert.Equal(t, "检测到同步冲突", zh_cn_messages[530])
	assert.Equal(t, "Sync conflict detected", en_messages[530])
	assert.NotContains(t, zh_cn_messages[530], "副本")
	assert.NotContains(t, en_messages[530], "copy")
}

func TestCode_Is(t *testing.T) {
	zh_cn_messages[999904] = "Is测试1"
	en_messages[999904] = "Is Test 1"
	zh_cn_messages[999905] = "Is测试2"
	en_messages[999905] = "Is Test 2"

	c1 := NewError(999904)
	c2 := NewError(999905)

	assert.ErrorIs(t, c1, c1)
	assert.ErrorIs(t, c1.WithDetails("some details"), c1)
	assert.ErrorIs(t, c1.WithData("data"), c1)
	assert.NotErrorIs(t, c1, c2)
	assert.NotErrorIs(t, c1.WithDetails("detail"), c2)
}

func TestNormalizeLangAndConcurrentDefaultLang(t *testing.T) {
	orig := GetGlobalDefaultLang()
	defer func() { _ = SetGlobalDefaultLang(orig) }()

	assert.Equal(t, "zh_cn", NormalizeLang("zh-CN"))
	assert.Equal(t, "zh_cn", NormalizeLang("zh-cn"))
	assert.Equal(t, "zh_cn", NormalizeLang("zh"))
	assert.Equal(t, "zh_cn", NormalizeLang("zh-TW"))
	assert.Equal(t, "en", NormalizeLang("en-GB"))

	assert.Equal(t, zh_cn_messages[540], ErrorUpgradeInContainer.MsgIn("zh-cn"))
	assert.Equal(t, zh_cn_messages[540], ErrorUpgradeInContainer.MsgIn("zh"))
	assert.Equal(t, en_messages[540], ErrorUpgradeInContainer.MsgIn("en"))

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if (idx+j)%2 == 0 {
					_ = SetGlobalDefaultLang("zh-CN")
				} else {
					_ = SetGlobalDefaultLang("en")
				}
				_ = GetGlobalDefaultLang()
				_ = ErrorUpgradeInContainer.Msg()
			}
		}(i)
	}
	wg.Wait()
}
