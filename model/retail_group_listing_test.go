package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/require"
)

// TestRetailGroupListingDatabases verifies versioned withdrawal, live Key counts and restoration without deleting history.
func TestRetailGroupListingDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			config := filepath.Join(t.TempDir(), "retail.json")
			require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
			t.Setenv("RETAIL_RELAY_CONFIG", config)
			raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
			require.NoError(t, err)
			var book retailprice.Book
			require.NoError(t, common.Unmarshal(raw, &book))
			now := time.Now().Unix()
			book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
			book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
			book.Products[0].Public, book.Products[0].BindingGroup = true, "standard"
			book.Products[0].UserGroups = nil
			second := book.Products[0]
			second.ID, second.Name, second.BindingGroup = "second", "second", "second"
			book.Products = append(book.Products, second)
			version, err := PublishRetailPriceBook(0, book, nil, 1)
			require.NoError(t, err)

			var existingID int
			for _, name := range []string{"existing", "deleted"} {
				token := Token{UserId: 1, Key: name, ServiceMode: TokenServiceRetail}
				require.NoError(t, db.Create(&token).Error)
				require.NoError(t, db.Create(&RetailKeyPricePolicy{TokenID: token.Id, UserID: 1, Payload: `{"product_id":"standard"}`}).Error)
				if name == "deleted" {
					require.NoError(t, db.Delete(&token).Error)
				} else {
					existingID = token.Id
				}
			}
			ctx := context.Background()
			preview, err := ReviewRetailGroupListing(ctx, "standard", version, true, nil, 1)
			require.NoError(t, err)
			require.Equal(t, 1, preview.Keys)
			_, err = ReviewRetailGroupListing(ctx, "standard", version-1, true, &preview.Keys, 1)
			require.Error(t, err)
			token := Token{UserId: 1, Key: "new", ServiceMode: TokenServiceRetail}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, db.Create(&RetailKeyPricePolicy{TokenID: token.Id, UserID: 1, Payload: `{"product_id":"standard"}`}).Error)
			_, err = ReviewRetailGroupListing(ctx, "standard", version, true, &preview.Keys, 1)
			require.ErrorIs(t, err, ErrRetailPriceConflict)
			count := 2
			saved, err := ReviewRetailGroupListing(ctx, "standard", version, true, &count, 1)
			require.NoError(t, err)
			require.Equal(t, version+1, saved.Version)
			current, _, err := GetRetailPriceBook()
			require.NoError(t, err)
			require.False(t, current.Products[0].AllowsGroup("default"))
			require.True(t, current.Products[1].AllowsGroup("default"))
			require.Equal(t, book.Products[0].Routes, current.Products[0].Routes)
			var prior RetailPriceVersion
			require.NoError(t, db.First(&prior, "version = ?", version).Error)
			require.NotContains(t, prior.Payload, `"withdrawn"`)

			// An older full-book editor does not know the listing flag and cannot re-enable the group.
			next, err := PublishRetailPriceBook(saved.Version, book, nil, 1)
			require.NoError(t, err)
			current, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			require.True(t, current.Products[0].Withdrawn)
			restored, err := ReviewRetailGroupListing(ctx, "standard", next, false, &count, 1)
			require.NoError(t, err)
			require.Equal(t, next+1, restored.Version)
			current, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			require.True(t, current.Products[0].AllowsGroup("default"))

			_, err = ReviewRetailGroupDeletion(ctx, "standard", restored.Version, nil, 1)
			require.ErrorIs(t, err, ErrRetailGroupStillListed)
			withdrawn, err := ReviewRetailGroupListing(ctx, "standard", restored.Version, true, &count, 1)
			require.NoError(t, err)
			preview, err = ReviewRetailGroupDeletion(ctx, "standard", withdrawn.Version, nil, 1)
			require.NoError(t, err)
			require.Equal(t, 2, preview.Keys)
			_, err = ReviewRetailGroupDeletion(ctx, "standard", withdrawn.Version, &preview.Keys, 1)
			require.ErrorIs(t, err, ErrRetailGroupHasKeys)
			move := db.Model(&RetailKeyPricePolicy{}).Where("token_id IN ?", []int{existingID, token.Id}).
				Update("payload", `{"product_id":"second"}`)
			require.NoError(t, move.Error)
			require.EqualValues(t, 2, move.RowsAffected)
			version, err = mutateRetailPriceBook(ctx, withdrawn.Version, 1, false, func(current *retailprice.Book) error {
				current.GroupBindings = []retailprice.GroupBinding{
					{LocalGroup: "standard", ChannelID: 101, UpstreamGroup: "shared"},
					{LocalGroup: "second", ChannelID: 101, UpstreamGroup: "shared"},
				}
				current.CredentialGroups = map[int]string{101: "shared"}
				return nil
			})
			require.NoError(t, err)
			preview, err = ReviewRetailGroupDeletion(ctx, "standard", version, nil, 1)
			require.NoError(t, err)
			require.Zero(t, preview.Keys)
			deleted, err := ReviewRetailGroupDeletion(ctx, "standard", version, &preview.Keys, 1)
			require.NoError(t, err)
			require.Equal(t, version+1, deleted.Version)
			current, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			require.Equal(t, "second", current.Products[0].ID)
			require.Len(t, current.Products, 1)
			require.Len(t, current.GroupBindings, 1)
			require.Equal(t, "second", current.GroupBindings[0].LocalGroup)
			require.Equal(t, "shared", current.CredentialGroups[101])
			prior = RetailPriceVersion{}
			require.NoError(t, db.First(&prior, "version = ?", version).Error)
			require.Contains(t, prior.Payload, `"local_group":"standard"`)
		})
	}
}
