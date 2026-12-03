/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { PencilLine } from "lucide-react";
import { createContext, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ConfirmDialog } from "@/components/confirm-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  getRetailPricing,
  renameRetailGroup,
} from "@/features/channels/retail-pricing-api";
import { getServerErrorMessage } from "@/lib/server-error-message";

export const LinkedGroupNames = createContext<ReadonlyMap<
  string,
  string
> | null>(null);

/** 账号配置仍按固定标识保存。只从已发布目录取名称，不把调用组写成新的账号权限。
 * @param props 当前管理员会话及需要访问公开名称的账号表单。
 * @return 使用同一份价表名称的表单；目录加载失败时可重新读取。
 */
export function LinkedAccountGroups(props: {
  identity: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const prices = useQuery({
    queryKey: ["retail-pricing", props.identity],
    queryFn: ({ signal }) => getRetailPricing(signal),
    retry: false,
  });
  const names = useMemo(() => {
    const result = new Map<string, string>();
    for (const p of prices.data?.book.products ?? []) {
      if (p.public && p.binding_group) result.set(p.binding_group, p.name);
    }
    return result;
  }, [prices.data]);
  // 首次读取失败时不能把已上架组误当成可以在账号页独立改名的普通组。
  if (!prices.data)
    return prices.isError ? (
      <div role="alert">
        {t("Failed to load pricing")}{" "}
        <Button onClick={() => void prices.refetch()}>{t("Retry")}</Button>
      </div>
    ) : (
      <p>{t("Loading...")}</p>
    );
  return (
    <LinkedGroupNames.Provider value={names}>
      {props.children}
    </LinkedGroupNames.Provider>
  );
}

/** 单独保存名称，关闭或重试都不触发上游模型读取。表单使用打开时的版本检测并发修改。
 * @param props 价表中的商品编号、名称及版本。
 * @return 列表操作和改名弹窗。
 */
export function RenameGroupButton(props: {
  id: string;
  name: string;
  version: number;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const [draft, setDraft] = useState<{
    version: number;
    original: string;
    name: string;
  } | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  /** 只有服务端保存成功后才刷新两个页面共用的价表；冲突保留输入供管理员核对。 */
  async function save() {
    if (!draft || saving) return;
    setSaving(true);
    setError("");
    try {
      await renameRetailGroup(props.id, draft.version, draft.name.trim());
      await Promise.all(
        [
          "retail-pricing",
          "retail-key-library",
          "retail-catalog",
          "upstream-keys",
          "retail-key-pricing",
          "studio",
          "studio-current",
        ].map((key) => client.invalidateQueries({ queryKey: [key] })),
      );
      setDraft(null);
      toast.success(t("Saved"));
    } catch (e) {
      setError(t(getServerErrorMessage(e)));
      // 冲突时回读最新目录，关闭并重新打开即可按新版本提交，不自动覆盖另一个管理员。
      void client.invalidateQueries({ queryKey: ["retail-pricing"] });
    } finally {
      setSaving(false);
    }
  }
  return (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        className="gm-rename"
        title={t("Rename")}
        aria-label={`${t("Rename")} · ${props.name}`}
        onClick={() => {
          setError("");
          setDraft({
            name: props.name,
            original: props.name,
            version: props.version,
          });
        }}
      >
        <PencilLine aria-hidden />
      </Button>
      {draft && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !saving) setDraft(null);
          }}
          title={`${t("Rename")} · ${draft.original}`}
          desc={t(
            "Call group routes and account pricing will show the new name.",
          )}
          confirmText={t("Save")}
          handleConfirm={() => void save()}
          isLoading={saving}
          disabled={!draft.name.trim() || draft.name.trim() === draft.original}
        >
          <label className="grid gap-2 text-sm font-medium">
            {t("Group name")}
            <Input
              value={draft.name}
              disabled={saving}
              maxLength={100}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })}
            />
          </label>
          {error && (
            <p className="text-sm text-destructive" role="alert">
              {error}
            </p>
          )}
        </ConfirmDialog>
      )}
    </>
  );
}
