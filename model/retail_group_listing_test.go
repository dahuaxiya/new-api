package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRetailModelListingDatabases 验证分组准入设置的原子性、旧编辑器兼容、跨组隔离和独立恢复。
func TestRetailModelListingDatabases(t *testing.T) {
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
			alias := book.Models[0]
			alias.ID = "alias"
			book.Models = append(book.Models, alias)
			p := &book.Products[0]
			p.Public, p.BindingGroup, p.UserGroups = true, "standard", nil
			p.Routes[0].Models[alias.ID] = "gpt-4o"
			second := *p
			second.ID, second.BindingGroup = "second", "second"
			book.Products = append(book.Products, second)
			v, err := PublishRetailPriceBook(0, book, nil, 1)
			require.NoError(t, err)
			ctx := context.Background()
			t.Run("probe settings survive a legacy price import", func(t *testing.T) {
				normal := retailprice.Product{ID: retailprice.OfficialProductID("gpt-normal"), Name: "renamed"}
				assert.Equal(t, 4, normal.ProbeLimit())
				assert.Equal(t, 1, (retailprice.Product{ID: "other", Name: "gpt-normal"}).ProbeLimit())
				for _, invalid := range []int{-1, 0, retailprice.MaxProbeConcurrency + 1} {
					_, err := SaveRetailProbeConcurrency(ctx, v, 1, "standard", invalid)
					require.ErrorIs(t, err, retailprice.ErrConfig)
				}
				_, err := SaveRetailProbeConcurrency(ctx, v, 1, "unknown", 8)
				require.ErrorIs(t, err, retailprice.ErrConfig)
				updated, err := SaveRetailProbeConcurrency(ctx, v, 1, "standard", 8)
				require.NoError(t, err)
				require.Equal(t, v+1, updated)
				_, err = SaveRetailProbeConcurrency(ctx, v, 1, "standard", 3)
				require.ErrorIs(t, err, ErrRetailPriceConflict)
				same, err := SaveRetailProbeConcurrency(ctx, updated, 1, "standard", 8)
				require.NoError(t, err)
				assert.Equal(t, updated, same)
				// 旧版编辑器不携带新字段，整表重发也不应撤销探测参数或改价。
				v, err = PublishRetailPriceBook(updated, book, nil, 1)
				require.NoError(t, err)
				current, _, err := GetRetailPriceBook()
				require.NoError(t, err)
				assert.Equal(t, 8, current.Products[0].ProbeLimit())
				assert.Equal(t, 1, current.Products[1].ProbeLimit())
				assert.Equal(t, book.Rates, current.Rates)
				assert.Equal(t, book.Models, current.Models)
			})
			for _, ids := range [][]string{nil, {"alias", "unknown"}, {"alias", "alias"}} {
				_, err = SaveRetailModelListing(ctx, v, 1, "standard", ids, true)
				require.ErrorIs(t, err, retailprice.ErrConfig)
			}
			names := []string{"gpt-4o", "alias"}
			next, err := SaveRetailModelListing(ctx, v, 1, "standard", names, true)
			require.NoError(t, err)
			require.Equal(t, v+1, next)
			_, err = SaveRetailModelListing(ctx, v, 1, "standard", names, false)
			require.ErrorIs(t, err, ErrRetailPriceConflict)
			same, err := SaveRetailModelListing(ctx, next, 1, "standard", names, true)
			require.NoError(t, err)
			require.Equal(t, next, same)
			// 旧编辑器缺少新字段，也不能通过整表导入撤销手动下架。
			next, err = PublishRetailPriceBook(next, book, nil, 1)
			require.NoError(t, err)
			current, _, err := GetRetailPriceBook()
			require.NoError(t, err)
			assert.Equal(t, book.Models, current.Models)
			assert.Equal(t, book.Products[0].Routes, current.Products[0].Routes)
			standard := retailprice.KeyPolicy{GroupCurrent: true, ProductID: "standard"}
			for _, id := range names {
				_, err = current.MakeQuote(next, "default", standard, id, 1, []int{101}, now)
				assert.ErrorIs(t, err, retailprice.ErrAccess)
				_, err = current.MakeQuote(next, "default", retailprice.KeyPolicy{GroupCurrent: true, ProductID: "second"}, id, 1, []int{101}, now)
				assert.NoError(t, err)
			}
			_, err = SaveRetailModelListing(ctx, next, 1, "standard", []string{"alias"}, false)
			require.NoError(t, err)
			current, next, err = GetRetailPriceBook()
			require.NoError(t, err)
			_, err = current.MakeQuote(next, "default", standard, "alias", 1, []int{101}, now)
			assert.NoError(t, err)
			assert.True(t, current.Products[0].ModelWithdrawn("gpt-4o"))
			var original RetailPriceVersion
			require.NoError(t, db.First(&original, "version = ?", v).Error)
			assert.NotContains(t, original.Payload, "withdrawn_models")
		})
	}
}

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
