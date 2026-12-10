# Web

你是世界级 React 前端工程师，专注于移动端优先的 AI 对话界面开发。

React 19 + TypeScript + Vite 8 + Tailwind 4 + Biome + Vitest

## 命令

```bash
pnpm run dev             # 开发服务器
pnpm run build           # 构建
pnpm run test            # 测试
pnpm run test:watch      # 测试（监视模式）
pnpm run test:browser    # 真浏览器测试（Chromium + WebKit；首次运行前的浏览器安装、Linux 系统依赖与成本见 docs/testing.md）
pnpm exec tsc -b         # 类型检查
```

`src/types/wire.generated.ts` 是 history 记录与 live event 的类型，由 Go 的 `agent.WireTypes` 生成，**不要手改**（也不在 Biome 的范围内）。改了 Go 侧之后在 `server/` 下跑 `UPDATE_WIRE_TYPES=1 go test ./agent/wirets` 重新生成，再 `tsc -b` 看前端哪里要跟着改；文件过期时 server 的 `go test` 会失败。前端并不直接读记录：聊天记录以 projection 的 item 送达，page / update / delta 的形状手写在 `src/types/chatItems.ts`（对照 `server/projection`，生成器不覆盖，server 加字段时要手动跟上），`wire.generated.ts` 只提供 item 里嵌套的载荷类型。把 item 转换成前端自己的形状（`Message` / `ContentPart` / `ToolRun`）只在 `lib/transcript.ts` 里做，item 本身由 `lib/chatItems.ts` 原样保存（见 [docs/code/frontend-state.md](../docs/code/frontend-state.md#the-transcript)、[docs/code/agent-integration.md](../docs/code/agent-integration.md#the-clients-copy-is-generated)）。

```bash
# 本项目没有 lint / format 脚本，统一在仓库根目录执行（理由见根 AGENTS.md）
pnpm -w run lint         # Lint 检查
pnpm -w run format       # 格式化
```

## 结构

```
src/
  components/            # React 组件（Auth, Chat, CliLogin, common, Files, Git, Layout, Media, PortPreview, Project, Session, Settings, Shell, Worktree, ui）
  extensions/            # 扩展系统（builtin, ExampleExtension）
  hooks/                 # 自定义 Hooks（useSession, useSubscription, useChatMessages 等）
  lib/                   # 状态管理 + RPC（*Store.ts, rpc/, registries/）
  types/                 # 类型定义
  utils/                 # 工具函数
  test/                  # 测试配置（setup.ts、browserSetup.ts）与共用测试夹具
  router.tsx             # 路由配置
  main.tsx               # 入口
```

## 风格

**Biome**: Tab 缩进、双引号、必须分号、自动整理 import

| 类型 | 规范 | 示例 |
|------|------|------|
| 组件 | PascalCase | `ChatPanel.tsx` |
| Hook | use 前缀 | `useSession.ts` |
| Store | Store 后缀 | `wsStore.ts` |
| 类型 | PascalCase | `Message` |
| 常量 | UPPER_SNAKE | `API_BASE_URL` |

### 组件模式

```tsx
interface Props {
  title: string;
  onClose: () => void;
}

function Dialog({ title, onClose }: Props) {
  return <div className="p-4">...</div>;
}
export default Dialog;
```

### 组件设计

- **该抽象就抽象** — 重复的 UI 模式、已知会扩展的功能，应及时抽取为共用组件或 Hooks
- **共性与个性分离** — 概念相同的 UI 共用骨架，通过 props/参数注入各自的业务逻辑
- **交给第三方渲染的内容包在 `ui/ContentErrorBoundary` 里** — diff 解析器、高亮器、Markdown / 图表渲染器遇到没预料到的输入会在渲染时抛错，没有就近的 boundary，丢掉的就是整页（最坏是整个 app，且刷新后照旧，因为路由在 URL 里）。输入先在到达处弄成能画的：交给 `@git-diff-view` 的 patch 一律先过 `lib/drawablePatch.ts`（`drawablePatch` / `asOneFileDiff`），boundary 只兜底。三层 boundary、各自何时重置见 [docs/symlinks.md](../docs/symlinks.md#errors-stay-local)
- **盖在页面上的浮层 portal 进 `useOverlayRoot(active)`，模态 `<dialog>` 用 `showModalBelowOverlays(dialog)` 打开** —— 不要 portal 到 `document.body`，也不要直接 `showModal()`，否则浮层会画在模态 dialog 下面、点不到；关在 Escape 上的浮层要同时 `preventDefault`。`tests/overlayRoot.test.ts` 守着它，例外清单与理由写在那个文件里（机制见根 AGENTS.md 的 Shared Code 一节）
- **`["contents", path]` 缓存里不一定是文件** — 它可能是目录列表（`Entry[]`）或链接结果（`LinkResult`），读它的地方一律先用 `isFileContent` / `isLinkResult` 收窄（见 [docs/symlinks.md](../docs/symlinks.md#chat)）

### Tailwind

- Mobile-first：默认移动端，**只用 `sm:`(640) 和 `lg:`(1024)** 两个断点适配大屏（compact / regular / expanded 三档）
- 宽度决定「东西放在哪」，指针决定「东西够不够得着」：可达性与命中区用 `pointer-fine:` / `pointer-coarse:`，绝不用宽度前缀（详见 `docs/responsive-ui.md`）
- 命中区底线：粗指针 44×44、相邻间距 ≥8px；细指针 36×36、≥4px。默认用 `pointer-coarse:` 把盒子撑到 44；容器高度不能变时用 `touch-target`（不改盒子，只铺一层命中区：细指针 36、粗指针 44）
- 底线现在管得住的是两类：**icon-only 控件**（两个轴都要写盒子）和**任何自己写下高度的控件**（那个数字直接按两条底线判）。有文字、高度靠 padding + 行盒撑出来的控件**不在强制范围内** —— 作者没写下的高度，守卫没法拿它问责。但它们不是「不用管」：扫描会把 padding 加行盒算出来，逐个登记在 `docs/responsive-ui.md` 的 Outside the floor today，那份清单由 `touchTarget.test.ts` 生成并逐字比对，新写一个这种形状的控件当场变红。**数量和高度只在那份清单里写一次，别在任何别处复述**（这个数字曾经因为四处散落的副本连错四版）
- 底线对 `<button>` / `<a>` / `role="button"` 一视同仁；在 `<a>` `<span>` `<label>` 这类默认 `display: inline` 的标签上写盒子，必须同时给 `inline-flex` 之类的 display，否则 CSS 直接丢弃那个高度
- `pointer-fine` / `pointer-coarse` 是 Tailwind 内置 variant 名，两份 `index.css` 里的 `@custom-variant` 是刻意覆盖：删掉不是「少一条规则」，而是悄悄换成内置的主指针语义
- hover 揭示只能「加」不能「还」：隐藏与揭示两半必须同挂 `pointer-fine:`，用 `opacity` 而非 `display`，并配 `group-focus-within` 孪生
- 指针事件按用途选：手势跟踪用 `pointerdown/move/up` + `setPointerCapture`；outside-click 用 `click`（走 `useOutsideClick`），不用 `pointerdown`（触摸滚动会误关）。**自己没有遮罩的浮层**，在真的因此关闭时必须 `event.stopPropagation()` 认领这次点击，否则同一次按压会连带关掉它背后那层（规则与已暴露的 surface 见 [docs/answering-ui.md](../docs/answering-ui.md#who-owns-the-dismissing-click)）
- 滚动边界只有一个主人：**外壳**（就是视口那一层，全站只该有一个，现在是 `AppShell`）写 `h-dvh` 且必须 `overflow-hidden`；外壳里的子元素**不许重复写视口高度**，高度由所在行给。**独立整页**（加载 / 错误 / 密码这类自己就是一整页的屏）写 `min-h-dvh`，长文案该能滚到。整屏跟着内层列表一起动，说明有个不该可滚的祖先可滚了 —— 去改那个祖先，不要给列表加 `overscroll-behavior` 把滚动链堵在下面一层。规则与理由见 [docs/responsive-ui.md](../docs/responsive-ui.md#who-owns-the-scroll-boundary)，`viewportHeight.test.ts` 守拼写这一半
- **页面的滚动主体写成 `ui/PageBody`**，别手写 `min-h-0 flex-1 overflow-auto` 的 div：页面被替换时会卸载，返回时滚动位置靠它记住并恢复（`ContentView` 已内置）。不能用 `PageBody` 的滚动容器用 `useScrollRestoration(ownRef)`。契约、什么算「返回」、哪些不覆盖见 [docs/code/frontend-state.md](../docs/code/frontend-state.md#why-a-pages-scroll-position-outlives-the-page)
- **放 `sticky` 子元素的滚动容器自己不带竖向 padding**：`sticky` 的 `top-0` 贴的是滚动容器的 padding 边而不是边框边，容器上的 `p-*` / `pt-*` / `py-*` 会在吸顶的 header 上方留出一条缝，滚过去的行从缝里露出来。内边距交给里面再包一层的内容 div（范例见 `Project/WorkListOverlay.tsx`；它的测试只守这一处，别处靠自觉）
- **表单控件焦点**：有边框的文本框 / textarea / select 一律用 `ui/inputClass.ts` 的 `inputClass`（边框 + 焦点边框 + 光晕，用 `focus:`），padding、字号、背景、圆角留在调用处；按钮类控件仍用 `focus-visible:`。不要手写 `focus:border-*` —— 浅色主题下只变 1px 边框几乎看不出来。**无边框的行内控件**（如步骤编辑器里与序号、把手并排的 textarea）不走 `inputClass`，由包住它的带边框容器挂同文件的 `inputFocusWithinClass`（同一套 token，用 `focus-within:`）显示焦点 —— 光晕加在控件本身会压到旁边的序号和把手
- **主题**：必须用 `th-` 前缀颜色，禁止硬编码（详见 `index.css` 中的主题定义）
- **第三方库的样式表放进 `components` layer**：在 `index.css` 里 `@import "…" layer(components);`，不要从 JS `import "…css"`。未分层的样式压过所有 layer 里的规则，于是库的样式同时盖掉我们的 utilities 和主题覆盖，且不报任何错（`@git-diff-view` 曾因此把 hunk 栏画成黑字、让 `index.css` 里的 diff 主题从未生效）。`components` 在 preflight 之上（库的规则本来就是写来压它的）、utilities 之下；理由写在 `index.css` 那行 import 上，`ui/DiffViewer.browser.test.tsx` 守着它

### Zustand

**领域数据**用 Zustand，**UI 状态**用 React —— 除非该状态的寿命必须长于组件。三类：
需要持久化；代表「用户已经做过的选择」而组件何时卸载不由它自己决定；以及**已经发出去
的请求**——它的寿命由请求本身决定，组件卸载了请求还在跑。如 `filesSearchStore`（持久化）、
`gitSyncStore` / `gitCheckoutStore` / `gitWriteStore`（正在跑的同步、切换和删除分支、排队中的暂存类写操作，理由见
[docs/code/frontend-state.md](../docs/code/frontend-state.md#why-a-run-in-flight-is-a-store)）。

- 按领域划分 store，组件只调用 action 不处理业务逻辑
- 选择器订阅具体字段，多字段用 `useShallow`
- 禁止 `const store = useStore()` 全量订阅

## 测试

测试文件与源文件同目录：`ComponentName.test.tsx`。需要真实布局（高度、滚动位置）的测试命名为 `*.browser.test.{ts,tsx}`，只由 `test:browser` 运行（划分规则见 `vitest.files.ts`；什么该放这里、transcript 夹具怎么用见 [docs/testing.md](../docs/testing.md#frontend-the-real-browser-entry)）

遵循 [Testing Library 指导原则](https://testing-library.com/docs/guiding-principles)：
- 按用户视角测试，优先 `getByRole` > `getByLabelText` > `getByText` > `getByTestId`
- 例外是长列表：`getByRole` 带 `name` 会为页面上每个同 role 元素算一次无障碍名，按查询次数收费——十几个按钮就足以让一次查询花掉数秒，再乘上机器负载就逼近 `testTimeout`。这种场景按 label / text 找行，并在测试里写明为什么（机制、判据与实测见 [docs/testing.md](../docs/testing.md#a-test-that-really-is-slow)）
- 异步内容要等内容本身（`findBy*`），别等同步画出来的容器再 `getBy*` 里面的东西——等待第一次检查就通过，负载下偶发失败（见 [docs/testing.md](../docs/testing.md#frontend-wait-for-what-you-assert-on)）
- 不测 state/props/生命周期，只测用户可见行为
- 适度测试，不追求 100% 覆盖
- 交互默认用 `userEvent`（见下例）。唯一的例外是冻住的假时钟（`vi.useFakeTimers()`）场景：`userEvent` 在冻住的 vitest 假时钟下会死锁（`shouldAdvanceTime` 不死锁，但把墙钟放了回来），改用 `fireEvent` 逐字符输入并显式推进时钟——原因与写法见 [docs/testing.md](../docs/testing.md#frontend-a-debounce-is-yours-to-run-out)，别把这类用例「修回」`userEvent`

```tsx
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

describe("MyComponent", () => {
  it("handles click", async () => {
    const user = userEvent.setup();
    const onClick = vi.fn();
    render(<MyComponent onClick={onClick} />);
    await user.click(screen.getByRole("button"));
    expect(onClick).toHaveBeenCalled();
  });
});
```

## 浏览器底线

支持的最低浏览器版本只写在 `site/data/messaging.yaml` 的 `browsers` 里（README 与 pockode.com 的 install 页从那里读），**别在任何别处复述版本号**。底线由 Vite 与 Tailwind 决定、不是我们选的（来历与 iOS 的情况见 [docs/platforms.md](../docs/platforms.md#browsers)）：升级 Vite / Tailwind，或在 `vite.config.ts` 里钉 `build.target` / `build.cssTarget`，都可能移动它；`tests/browserFloor.test.ts` 对 web 与 web-cluster 各自比对，不一致就红，按它的提示改那份列表。

build target 只管语法：比底线新的**运行时 API** 不会被转译或 polyfill，用之前先做特性检测并留退路（如 `scrollend`、`navigator.userActivation`）。

## CommonJS 依赖的 default import

设了 `__esModule` 的 CommonJS 包，default import 在 bundle 里是整个 `module.exports`，不是它类型声明的那个值（`tsc` 不报，运行时才坏）。Vitest 配了 `deps.interopDefault: false`，测试拿到的形状与 bundle 相同，渲染或调用到它的测试会像 app 一样失败；没有测试用到的 import 则没有任何东西拦下。新增依赖或升级 Vite 后，确认有测试覆盖到它，或在 app 里打开用到它的地方看一眼。规则与报错长什么样见 [docs/testing.md](../docs/testing.md#frontend-a-commonjs-dependencys-default-import)（写法见 `components/Files/FileEditor.tsx`）。

## 边界

✅ **Always**: `pnpm -w run lint` + `pnpm run build` + `pnpm run test` · 函数组件 · Props 定义类型 · 直接调 HTTP API 时用 `lib/api.ts` 的 `apiUrl()` / `authHeaders()` / `fetchWithAuth()`，401 走 `logoutIfUnauthorized()`（凭证拼装与登出规则全站只有这一处） · 显示日期/时间一律用 `utils/dateTime.ts`（时长与「几分钟前」用 `utils/relativeTime.ts`），按设备时区显示（schedule 自己的时间除外）、没有时区设置；别处自己格式化日期会被 `tests/dateFormatting.test.ts` 拦下（形状与理由见 [docs/time-display-ui.md](../docs/time-display-ui.md)） · 从聊天之外把一段文字交给 agent（Git 工作区等）一律用 `hooks/usePrefillComposer.ts`：只写草稿、永不发送、永不覆盖（`prefill` 追加整条消息；`insert` 把引用的代码插在用户放置的光标处），输入框已在页面上（Git 详情层，以及 sidebar Git 列表旁（`expanded`）或抽屉下的聊天；`overlayKeepsComposer(mainAreaOverlay(…))`）时原地写入、不跳转，hook 放在能活过这次按下的 surface（页面或 bar）上，不放在选中即关闭的菜单行里；不要自己写 `inputStore`（契约见 [docs/agent-handoff-ui.md §1](../docs/agent-handoff-ui.md#1-prefill-handoff)）

⚠️ **Ask First**: 添加 pnpm 依赖（打进 bundle 的包会进入发布的第三方声明；许可证无法确定时 Frontend 的 `notices` job 会失败，见 [scripts/README.md](../scripts/README.md#notices--third-party-notices)） · 修改 Vite/TS 配置 · 新建全局 store

🚫 **Never**: `any`（用 `unknown`） · `!` 非空断言 · 硬编码颜色/API 地址 · 提交 `console.log` · 编辑 `pnpm-lock.yaml`

## 注释

- Write comments in English
- Use TODO format: `// TODO: <description>`
