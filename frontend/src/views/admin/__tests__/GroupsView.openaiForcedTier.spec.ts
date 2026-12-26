import { defineComponent, h } from "vue";
import { flushPromises, mount } from "@vue/test-utils";
import { createPinia } from "pinia";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { AdminGroup } from "@/types";
import GroupsView from "@/views/admin/GroupsView.vue";

const {
  listGroups,
  getModelAllowlistCandidates,
  getUsageSummary,
  getCapacitySummary,
  getLiveCapability,
  createGroup,
  updateGroup,
} = vi.hoisted(() => ({
  listGroups: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  createGroup: vi.fn(),
  updateGroup: vi.fn(),
}));

vi.mock("@/api/admin", () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      getAll: vi.fn(),
      getModelAllowlistCandidates,
      getUsageSummary,
      getCapacitySummary,
      getLiveCapability,
      create: createGroup,
      update: updateGroup,
      delete: vi.fn(),
      duplicate: vi.fn(),
      updateSortOrder: vi.fn(),
    },
    accounts: {
      list: vi.fn(),
      getById: vi.fn(),
    },
  },
}));

vi.mock("@/stores/app", () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
  }),
}));

vi.mock("@/stores/onboarding", () => ({
  useOnboardingStore: () => ({
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn(),
  }),
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, values?: { price?: string }) =>
        key === "admin.groups.webSearchPricing.finalPricePreview" ? values?.price : key,
    }),
  };
});

const sourceGroup = {
  id: 42,
  name: "OpenAI",
  description: null,
  platform: "openai",
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: "active",
  subscription_type: "standard",
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  long_context_pricing_enabled: true,
  force_openai_fast: false,
  force_openai_ultrafast: false,
  free_openai_fast: false,
  model_pricing: [],
  profit_control_enabled: false,
  profit_min_margin: 0,
  profit_safety_buffer: 0,
  allow_image_generation: false,
  allow_batch_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  batch_image_discount_multiplier: 0.5,
  batch_image_hold_multiplier: 0.6,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  image_price_8k: null,
  video_rate_independent: false,
  video_rate_multiplier: 1,
  video_price_480p: null,
  video_price_720p: null,
  video_price_1080p: null,
  web_search_price_per_call: null,
  search_price_per_1k: null,
  audio_realtime_price_per_min: null,
  audio_tts_price_per_million_chars: null,
  audio_stt_price_per_hour: null,
  peak_rate_enabled: false,
  peak_start: "",
  peak_end: "",
  peak_rate_multiplier: 1,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  allow_live: false,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: "2026-09-05T00:00:00Z",
  updated_at: "2026-09-05T00:00:00Z",
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 1,
  active_account_count: 1,
  rate_limited_account_count: 0,
  models_list_config: undefined,
  codex_models_manifest_config: {
    enabled: false,
    account_ids: [],
    fallback_to_scheduler: false,
  },
  sort_order: 10,
} satisfies AdminGroup;

const AppLayoutStub = defineComponent({
  template: "<main><slot /></main>",
});

const TablePageLayoutStub = defineComponent({
  template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>',
});

const DataTableStub = defineComponent({
  props: {
    data: { type: Array, default: () => [] },
  },
  template: '<div><div v-if="data.length"><slot name="cell-actions" :row="data[0]" /></div></div>',
});

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
});

// 表单提交前会调用这些子组件的 validate()，自动桩不提供该方法。
const ValidatingFieldStub = defineComponent({
  setup(_, { expose }) {
    expose({ validate: () => true, resetValidation: () => undefined });
    return () => h("div");
  },
});

const mountView = () =>
  mount(GroupsView, {
    global: {
      plugins: [createPinia()],
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: true,
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        EmptyState: true,
        Select: true,
        PlatformIcon: true,
        Icon: true,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        ReasoningEffortPolicyFields: ValidatingFieldStub,
        CodexManifestAccountsField: ValidatingFieldStub,
        PricingEntryCard: true,
        VueDraggable: true,
      },
    },
  });

const openEditDialog = async (group: AdminGroup) => {
  listGroups.mockResolvedValue({
    items: [group],
    total: 1,
    page: 1,
    page_size: 20,
    pages: 1,
  });
  const wrapper = mountView();
  await flushPromises();
  const editButton = wrapper
    .findAll("button")
    .find((button) => button.text().includes("common.edit"));
  expect(editButton).toBeTruthy();
  await editButton!.trigger("click");
  await flushPromises();
  return wrapper;
};

const toggle = (
  wrapper: ReturnType<typeof mountView>,
  name: "fast" | "ultrafast",
) => wrapper.get(`[data-testid="edit-force-openai-${name}"]`);

const isOn = (wrapper: ReturnType<typeof mountView>, name: "fast" | "ultrafast") =>
  toggle(wrapper, name).attributes("aria-checked") === "true";

const submit = async (wrapper: ReturnType<typeof mountView>) => {
  await wrapper.get("#edit-group-form").trigger("submit");
  await flushPromises();
  expect(updateGroup).toHaveBeenCalledTimes(1);
  expect(updateGroup.mock.calls[0][0]).toBe(sourceGroup.id);
  return updateGroup.mock.calls[0][1];
};

describe("GroupsView OpenAI settings", () => {
  beforeEach(() => {
    localStorage.clear();
    listGroups.mockReset();
    getModelAllowlistCandidates.mockReset();
    getUsageSummary.mockReset();
    getCapacitySummary.mockReset();
    getLiveCapability.mockReset();
    createGroup.mockReset();
    updateGroup.mockReset();

    getModelAllowlistCandidates.mockResolvedValue([]);
    getUsageSummary.mockResolvedValue([]);
    getCapacitySummary.mockResolvedValue([]);
    getLiveCapability.mockResolvedValue({ supported: false });
    updateGroup.mockResolvedValue({});
  });

  it("enables weekend pricing without overwriting the fallback rate", async () => {
    const wrapper = await openEditDialog({ ...sourceGroup, rate_multiplier: 1.7 });
    expect(wrapper.find('[data-testid="weekly-rate-weekend"]').exists()).toBe(false);
    const fixed = wrapper.get('[data-tour="group-form-multiplier"]');
    const toggle = wrapper.get('[data-testid="weekly-rate-enabled"]');
    expect(fixed.attributes("disabled")).toBeUndefined();
    await fixed.setValue("");
    expect(toggle.attributes("disabled")).toBeDefined();
    await fixed.setValue(1.7);
    await toggle.trigger("click");
    expect(toggle.attributes("role")).toBe("switch");
    expect(wrapper.find('[data-testid="weekly-rate-weekend"]').exists()).toBe(false);
    expect(fixed.attributes("disabled")).toBeDefined();
    expect((fixed.element as HTMLInputElement).value).toBe("1.7");
    expect(await submit(wrapper)).toMatchObject({
      weekly_rate_mode: "weekend",
      rate_multiplier: 1.7,
    });
    wrapper.unmount();
  });

  it("isolates weekly editor changes until applied and drops stale quotes", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup, weekly_rate_mode: "weekend", rate_multiplier: 1.7,
      weekly_rate: { status: "active", multiplier: 0.8123, remaining_percent: 65.1 },
    });
    const open = () => wrapper.get('[data-testid="open-weekly-editor"]').trigger("click");
    await open();
    expect(wrapper.get('[data-testid="weekly-rate-rules"]').attributes("open")).toBeUndefined();
    await wrapper.get('[data-testid="max_multiplier"]').setValue(3);
    expect(wrapper.get('[data-testid="apply-weekly-rate"]').attributes("disabled")).toBeDefined();
    await wrapper.get('[data-testid="night_percent"]').setValue(17);
    await wrapper.get('[data-testid="cancel-weekly-rate"]').trigger("click");
    expect(wrapper.text()).toContain("0.8123×");
    await open();
    expect((wrapper.get('[data-testid="night_percent"]').element as HTMLInputElement).value).toBe("25");
    await wrapper.get('[data-testid="night_percent"]').setValue(0);
    await wrapper.get('[data-testid="max_multiplier"]').setValue(1.56);
    const fallback = wrapper.get('[data-testid="fallback"]');
    expect(fallback.attributes("disabled")).toBeDefined();
    await wrapper.get('[data-testid="editor-enabled"]').trigger("click");
    expect(fallback.attributes("disabled")).toBeUndefined();
    await fallback.setValue(0.725);
    await wrapper.get('[data-testid="editor-enabled"]').trigger("click");
    await wrapper.get('[data-testid="apply-weekly-rate"]').trigger("click");
    expect(wrapper.text()).not.toContain("0.8123×");
    expect(updateGroup).not.toHaveBeenCalled();
    expect(await submit(wrapper)).toMatchObject({
      weekly_rate_mode: "weekend",
      weekly_rate_config: { max_multiplier: 1.56, night_percent: 0, weekend_percent: 50 },
      rate_multiplier: 0.725,
    });
    wrapper.unmount();
  });

  it("shows the saved weekly quote and clears the mode when disabled", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup, weekly_rate_mode: "weekend", rate_multiplier: 1.7,
      weekly_rate: {
        status: "active", multiplier: 0.8123, remaining_percent: 65.1,
        planned_remaining_percent: 53.2, reset_at: "2026-12-28T03:30:00Z",
      },
    });
    const form = wrapper.get("#edit-group-form");
    expect(form.text()).toContain("0.8123×");
    expect(form.text()).toContain("65.10%");
    expect(form.text()).toContain("53.20%");
    expect(form.text()).toContain("11:30");
    expect(form.text()).toContain("$0.008123");
    await form.get('[data-testid="open-weekly-editor"]').trigger("click");
    await form.get('[data-testid="editor-weekend"]').trigger("click");
    await form.get('[data-testid="apply-weekly-rate"]').trigger("click");
    expect(form.text()).not.toContain("0.8123×");
    expect(form.text()).toContain("$0.017");
    await form.get('[data-testid="weekly-rate-enabled"]').trigger("click");
    expect(form.get('[data-tour="group-form-multiplier"]').attributes("disabled")).toBeUndefined();
    expect(await submit(wrapper)).toMatchObject({
      weekly_rate_mode: "",
      rate_multiplier: 1.7,
    });
    wrapper.unmount();
  });

  it("explains inactive dynamic pricing and keeps its mode on edit", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup, weekly_rate_mode: "standard",
      weekly_rate: {status: "account", multiplier: 1},
    });
    expect(wrapper.text()).toContain("admin.groups.weeklyRate.account");
    const toggle = wrapper.get('[data-testid="weekly-rate-enabled"]');
    await toggle.trigger("click");
    await toggle.trigger("click");
    await wrapper.get('[data-testid="open-weekly-editor"]').trigger("click");
    expect(wrapper.get('[data-testid="editor-weekend"]').attributes("aria-checked")).toBe("false");
    await wrapper.get('[data-testid="cancel-weekly-rate"]').trigger("click");
    expect(await submit(wrapper)).toMatchObject({ weekly_rate_mode: "standard" });
    wrapper.unmount();
  });

  it("shows both switches off for a group that follows the client", async () => {
    const wrapper = await openEditDialog(sourceGroup);

    expect(isOn(wrapper, "fast")).toBe(false);
    expect(isOn(wrapper, "ultrafast")).toBe(false);

    wrapper.unmount();
  });

  it.each([
    [{ force_openai_fast: true, force_openai_ultrafast: false }],
    [{ force_openai_fast: false, force_openai_ultrafast: true }],
    [{ force_openai_fast: true, force_openai_ultrafast: true }],
  ])("loads and resaves the stored flags %o unchanged", async (flags) => {
    const wrapper = await openEditDialog({ ...sourceGroup, ...flags });

    expect(isOn(wrapper, "fast")).toBe(flags.force_openai_fast);
    expect(isOn(wrapper, "ultrafast")).toBe(flags.force_openai_ultrafast);
    expect(await submit(wrapper)).toMatchObject(flags);

    wrapper.unmount();
  });

  it("turning on Ultra Fast keeps Force Fast as the fallback for other models", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup,
      force_openai_fast: true,
    });

    await toggle(wrapper, "ultrafast").trigger("click");
    expect(isOn(wrapper, "fast")).toBe(true);
    expect(isOn(wrapper, "ultrafast")).toBe(true);

    expect(await submit(wrapper)).toMatchObject({
      force_openai_fast: true,
      force_openai_ultrafast: true,
    });

    wrapper.unmount();
  });

  it("the two switches toggle independently", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup,
      force_openai_fast: true,
      force_openai_ultrafast: true,
    });

    await toggle(wrapper, "fast").trigger("click");
    expect(isOn(wrapper, "fast")).toBe(false);
    expect(isOn(wrapper, "ultrafast")).toBe(true);

    expect(await submit(wrapper)).toMatchObject({
      force_openai_fast: false,
      force_openai_ultrafast: true,
    });

    wrapper.unmount();
  });

  it("clears both flags when both switches are turned off", async () => {
    const wrapper = await openEditDialog({
      ...sourceGroup,
      force_openai_fast: true,
      force_openai_ultrafast: true,
    });

    await toggle(wrapper, "fast").trigger("click");
    await toggle(wrapper, "ultrafast").trigger("click");

    expect(await submit(wrapper)).toMatchObject({
      force_openai_fast: false,
      force_openai_ultrafast: false,
    });

    wrapper.unmount();
  });
});
