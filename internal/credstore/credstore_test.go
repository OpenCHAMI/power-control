package credstore

import (
	"context"
	"fmt"
	"sync"
	"testing"

	compcredentials "github.com/Cray-HPE/hms-compcredentials"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMockStore(t *testing.T) {
	username := "testname"
	password := "testpass"

	testStore := MockStore{
		Username: username,
		Password: password,
	}

	require.True(t, testStore.IsReady())

	gotUser, gotPass, gotError := testStore.GetCredentials("")
	require.NoError(t, gotError)
	require.Equal(t, username, gotUser)
	require.Equal(t, password, gotPass)
}

func TestNewVaultStoreRequiresLogger(t *testing.T) {
	_, err := NewVaultStore(context.Background(), VaultConfig{})
	require.Error(t, err)
}

func TestNewVaultStoreCancelledContextReturnsError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store, err := NewVaultStore(ctx, VaultConfig{Logger: logrus.New()})
	require.Nil(t, store)
	require.ErrorIs(t, err, context.Canceled)
}

type fakeSecureStorage struct{}

func (fakeSecureStorage) Store(string, interface{}) error                      { return nil }
func (fakeSecureStorage) StoreWithData(string, interface{}, interface{}) error { return nil }
func (fakeSecureStorage) Delete(string) error                                  { return nil }
func (fakeSecureStorage) LookupKeys(string) ([]string, error)                  { return nil, nil }
func (fakeSecureStorage) Lookup(_ string, output interface{}) error {
	if cred, ok := output.(*compcredentials.CompCredentials); ok {
		cred.Username = "bmc-user"
		cred.Password = "bmc-pass"
	}
	return nil
}

func TestVaultStoreConcurrentGetControllerCredentials(t *testing.T) {
	store := &VAULTv0{
		logger:            logrus.New(),
		credCacheDuration: 60,
		credStoreReady:    true,
		credsCacheMap:     make(map[string]CompCredCached),
		credStore:         compcredentials.NewCompCredStore("hms-creds", fakeSecureStorage{}),
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				xname := fmt.Sprintf("x0c0s%db0n%d", id%4, j%4)
				u, p, err := store.GetControllerCredentials(xname)
				assert.NoError(t, err)
				assert.Equal(t, "bmc-user", u)
				assert.Equal(t, "bmc-pass", p)
			}
		}(i)
	}
	wg.Wait()
}
