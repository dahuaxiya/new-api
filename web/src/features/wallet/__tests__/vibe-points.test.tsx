import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";

import { api } from "@/lib/api";

import { VibePoints } from "../components/vibe-points";

/** 电脑展示支付宝生成的原码，手机链接另行唤起收银台，避免扫码只能打开一张图片。 */
it("shows the provider QR image and keeps the mobile checkout link separate", async () => {
  const qr = "https://mobilecodec.alipay.com/show.htm?code=test";
  const url = "alipays://platformapi/startapp?appId=test";
  vi.spyOn(api, "get").mockResolvedValue({
    data: {
      success: true,
      data: {
        enabled: true,
        remaining: 0,
        quota_per_unit: 100,
        quota_per_point: 100,
        options: [
          { sku_id: "s1", display_name: "Pack", quota_amount: 10, price: "10" },
        ],
      },
    },
  });
  vi.spyOn(api, "post").mockResolvedValue({
    data: {
      success: true,
      data: {
        purchase_url: url,
        purchase_qr_code: qr,
        expire_time: "04:01:15",
      },
    },
  });
  const page = render(
    <QueryClientProvider client={new QueryClient()}>
      <VibePoints buyer={43} onCredit={vi.fn()} />
    </QueryClientProvider>,
  );
  try {
    await userEvent.click(await screen.findByRole("button", { name: /Pack/ }));
    expect(await screen.findByRole("img")).toHaveAttribute("src", qr);
    expect(screen.getByRole("link", { name: "Open Alipay" })).toHaveAttribute(
      "href",
      url,
    );
  } finally {
    page.unmount();
    sessionStorage.clear();
    vi.restoreAllMocks();
  }
});

/** 断线后的页面刷新只能查原意图；从购买页返回或读取余额都不应自动发起核销。 */
it("recovers the same exchange after reload without submitting another spend", async () => {
  const buyer = 42;
  const onCredit = vi.fn().mockResolvedValue(undefined);
  vi.spyOn(api, "get").mockResolvedValue({
    data: {
      success: true,
      data: {
        enabled: true,
        remaining: 2,
        quota_per_unit: 100,
        quota_per_point: 20,
        options: [],
      },
    },
  });
  const post = vi
    .spyOn(api, "post")
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({
      data: { success: true, data: { status: "credited" } },
    });
  const mount = () =>
    render(
      <QueryClientProvider client={new QueryClient()}>
        <VibePoints buyer={buyer} onCredit={onCredit} />
      </QueryClientProvider>,
    );
  const click = userEvent.setup();
  const page = mount();
  try {
    await click.click(
      await screen.findByRole("button", { name: "Exchange for API credit" }),
    );
    await screen.findByText("Vibe Pay points are temporarily unavailable");
    const id = sessionStorage.getItem(`vibe:${buyer}:redeem`);
    expect(id).toBeTruthy();
    expect(post).toHaveBeenCalledWith("/api/user/wallet/vibe-points/redeem", {
      intent: id,
      points: 1,
      rate: 20,
    });
    page.unmount();
    const next = mount();
    try {
      const check = await screen.findByRole("button", {
        name: "Check exchange result",
      });
      expect(post).toHaveBeenCalledTimes(1);
      await click.click(check);
      await screen.findByText("Points exchanged for API credit");
      expect(post).toHaveBeenLastCalledWith(
        "/api/user/wallet/vibe-points/redeem",
        { intent: id },
      );
      expect(onCredit).toHaveBeenCalledTimes(1);
      expect(sessionStorage.getItem(`vibe:${buyer}:redeem`)).toBeNull();
    } finally {
      next.unmount();
    }
  } finally {
    page.unmount();
    sessionStorage.clear();
    vi.restoreAllMocks();
  }
});
