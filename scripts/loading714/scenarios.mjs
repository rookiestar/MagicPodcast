// #714 加载体验专项场景定义。
//
// marks：逐帧采样的关键元素。selectors 依次尝试，第一个命中并可见的元素生效。
//   text: true 时取元素内首个可见文本矩形（可读判定）。
// delay：对 /api/v1/ 路径注入延迟（按 pathname includes 匹配）。
// blockApi：直接失败对应接口（单区失败场景）。
// blockAssets：按 URL glob 阻断资源（图片/字体场景）。
// loadedMark：只在数据到达后渲染的元素，用于确定“完成时刻”。
// jumpMarks：计算 waiting→loaded 位移的标记。
// shots：补拍的阶段截图（early=初入 waiting=持续等待 loaded=完成）。
//
// 基线（改动前）选择器与改动后选择器并列在 selectors 中，保证同一场景文件
// 可以前后对照运行。

export const SCENARIOS = {
  // ============ A2：手机首入「我的播客」 ============
  // 复现样本：标签与节目分别延迟，复测首张封面 waiting→loaded 位移。
  "podcasts-390": {
    path: "/podcasts",
    viewport: "390",
    delay: [
      { match: "/api/v1/tags", ms: 3000 },
      { match: "/api/v1/podcasts", ms: 3200 },
    ],
    settleMs: 7000,
    shotTimes: { early: 140, waiting: 1650, waitingLate: 2650, loaded: 6800 },
    loadedMark: "firstPodcastTitle",
    jumpMarks: ["firstCover", "toolbarDescription"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          'div[class~="pt-[100%]"]',
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      firstPodcastTitle: {
        text: true,
        selectors: [".podcast-library-card:not(.is-skeleton) h3"],
      },
      toolbarDescription: {
        text: true,
        selectors: [".page-toolbar-mobile-description", ".page-toolbar-description"],
      },
      pageTitle: {
        text: true,
        selectors: [".page-toolbar-mobile-copy h1", ".page-toolbar h1"],
      },
      tagFilter: { selector: ".podcast-library-filters" },
      skeletonChips: { selector: ".podcast-library-filter-tag.is-skeleton, .animate-pulse .bg-slate-200" },
    },
  },

  // 标签先到、节目后到（顺序交换）。
  "podcasts-390-tags-first": {
    path: "/podcasts",
    viewport: "390",
    delay: [
      { match: "/api/v1/tags", ms: 300 },
      { match: "/api/v1/podcasts", ms: 3200 },
    ],
    settleMs: 7000,
    shotTimes: { waiting: 1650, waitingLate: 2650, loaded: 6800 },
    loadedMark: "firstPodcastTitle",
    jumpMarks: ["firstCover"],
    shots: ["waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          'div[class~="pt-[100%]"]',
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      firstPodcastTitle: {
        text: true,
        selectors: [".podcast-library-card:not(.is-skeleton) h3"],
      },
      tagFilter: { selector: ".podcast-library-filters" },
    },
  },

  // 节目先到、标签后到。
  "podcasts-390-podcasts-first": {
    path: "/podcasts",
    viewport: "390",
    delay: [
      { match: "/api/v1/tags", ms: 1800 },
      { match: "/api/v1/podcasts", ms: 300 },
    ],
    loadedMark: "realTagChip",
    jumpMarks: ["firstCover", "firstPodcastTitle"],
    shots: ["waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          'div[class~="pt-[100%]"]',
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      firstPodcastTitle: {
        text: true,
        selectors: [".podcast-library-card:not(.is-skeleton) h3"],
      },
      realTagChip: { text: true, selectors: [".podcast-library-filter-tag .podcast-library-filter-chip span:last-child"] },
    },
  },

  // 桌面对照：大封面与报告衔接。
  "podcasts-1440": {
    path: "/podcasts",
    viewport: "1440",
    delay: [
      { match: "/api/v1/tags", ms: 3000 },
      { match: "/api/v1/podcasts", ms: 3200 },
    ],
    settleMs: 7000,
    shotTimes: { early: 140, waiting: 1650, waitingLate: 2650, loaded: 6800 },
    loadedMark: "firstPodcastTitle",
    jumpMarks: ["firstCover", "toolbarDescription"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          'div[class~="pt-[100%]"]',
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      firstPodcastTitle: {
        text: true,
        selectors: [".podcast-library-card:not(.is-skeleton) h3"],
      },
      toolbarDescription: {
        text: true,
        selectors: [".page-toolbar-description"],
      },
    },
  },

  // ============ A3：手机首页 报告与最近更新 ============
  // 复现样本：报告与列表延迟，复测「最近更新」标题 waiting→loaded 位移。
  "discovery-390": {
    path: "/discovery",
    viewport: "390",
    delay: [
      { match: "/api/v1/discovery/reports", ms: 3000 },
      { match: "/api/v1/discovery/candidates", ms: 3200 },
    ],
    settleMs: 7500,
    shotTimes: { early: 1000, waiting: 3200, loaded: 6800 },
    loadedMark: "firstCandidateTitle",
    jumpMarks: ["streamHeading", "reportSection"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      streamHeading: {
        selectors: [".discovery-section-heading", ".discovery-loading-header"],
      },
      reportSection: { selector: ".workflow-report-workbench" },
      reportKicker: { text: true, selectors: [".workflow-report-kicker", ".discovery-loading-header .discovery-skeleton-heading"] },
      firstCandidateTitle: {
        text: true,
        selectors: [".discovery-candidate-copy strong a", ".discovery-candidate-copy strong"],
      },
    },
  },

  // 报告先到、列表后到。
  "discovery-390-report-first": {
    path: "/discovery",
    viewport: "390",
    delay: [
      { match: "/api/v1/discovery/reports", ms: 300 },
      { match: "/api/v1/discovery/candidates", ms: 1800 },
    ],
    loadedMark: "firstCandidateTitle",
    jumpMarks: ["streamHeading", "reportSection"],
    shots: ["waiting", "loaded"],
    marks: {
      streamHeading: {
        selectors: [".discovery-section-heading", ".discovery-loading-header"],
      },
      reportSection: { selector: ".workflow-report-workbench" },
      firstCandidateTitle: {
        text: true,
        selectors: [".discovery-candidate-copy strong a", ".discovery-candidate-copy strong"],
      },
    },
  },

  // 列表先到、报告后到。
  "discovery-390-list-first": {
    path: "/discovery",
    viewport: "390",
    delay: [
      { match: "/api/v1/discovery/reports", ms: 1800 },
      { match: "/api/v1/discovery/candidates", ms: 300 },
    ],
    loadedMark: "reportSectionReal",
    jumpMarks: ["streamHeading", "reportSection"],
    shots: ["waiting", "loaded"],
    marks: {
      streamHeading: {
        selectors: [".discovery-section-heading", ".discovery-loading-header"],
      },
      reportSection: { selector: ".workflow-report-workbench" },
      reportSectionReal: { selector: ".workflow-report-workbench:not(.is-loading)" },
      firstCandidateTitle: {
        text: true,
        selectors: [".discovery-candidate-copy strong a", ".discovery-candidate-copy strong"],
      },
    },
  },

  "discovery-1440": {
    path: "/discovery",
    viewport: "1440",
    delay: [
      { match: "/api/v1/discovery/reports", ms: 1100 },
      { match: "/api/v1/discovery/candidates", ms: 1700 },
    ],
    settleMs: 5000,
    loadedMark: "firstCandidateTitle",
    jumpMarks: ["streamHeading", "reportSection"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      streamHeading: {
        selectors: [".discovery-section-heading", ".discovery-loading-header"],
      },
      reportSection: { selector: ".workflow-report-workbench" },
      firstCandidateTitle: {
        text: true,
        selectors: [".discovery-candidate-copy strong a", ".discovery-candidate-copy strong"],
      },
    },
  },

  // ============ A1：响应时长分级（/podcasts 390 为代表） ============
  // 约 100ms → 直接显示；500ms → 仅有占位；1500ms → 占位加说明。
  "a1-100": {
    path: "/podcasts",
    viewport: "390",
    delay: [{ match: "/api/v1/podcasts", ms: 2600 }, { match: "/api/v1/tags", ms: 2600 }],
    settleMs: 6400,
    loadedMark: "firstPodcastTitle",
    shots: ["loaded"],
    marks: {
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
      hint: { text: true, selectors: [".editorial-loading-hint"] },
      skeleton: { selector: ".podcast-library-card.is-skeleton" },
    },
  },
  "a1-500": {
    path: "/podcasts",
    viewport: "390",
    delay: [{ match: "/api/v1/podcasts", ms: 3000 }, { match: "/api/v1/tags", ms: 3000 }],
    settleMs: 6800,
    loadedMark: "firstPodcastTitle",
    shots: ["loaded"],
    marks: {
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
      hint: { text: true, selectors: [".editorial-loading-hint"] },
      skeleton: { selector: ".podcast-library-card.is-skeleton" },
    },
  },
  "a1-1500": {
    path: "/podcasts",
    viewport: "390",
    delay: [{ match: "/api/v1/podcasts", ms: 3600 }, { match: "/api/v1/tags", ms: 3600 }],
    settleMs: 6200,
    loadedMark: "firstPodcastTitle",
    shots: ["loaded"],
    marks: {
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
      hint: { text: true, selectors: [".editorial-loading-hint"] },
      skeleton: { selector: ".podcast-library-card.is-skeleton" },
    },
  },

  // ============ 视口扫描（A2/A8 证据）：同一场景换视口 ============
  ...Object.fromEntries(["320", "767", "768", "1728"].flatMap((vp) => [
    [`podcasts-${vp}`, {
      path: "/podcasts",
      viewport: vp,
      delay: [
        { match: "/api/v1/tags", ms: 3000 },
        { match: "/api/v1/podcasts", ms: 3200 },
      ],
      settleMs: 7000,
      shotTimes: { early: 140, waiting: 1650, waitingLate: 2650, loaded: 6800 },
      loadedMark: "firstPodcastTitle",
      jumpMarks: ["firstCover", "toolbarDescription"],
      shots: ["waiting", "loaded"],
      marks: {
        firstCover: {
          selectors: [
            ".podcast-library-card.is-skeleton .podcast-library-card-cover",
            'div[class~="pt-[100%]"]',
            ".podcast-library-card .podcast-library-card-cover",
          ],
        },
        firstPodcastTitle: {
          text: true,
          selectors: [".podcast-library-card:not(.is-skeleton) h3"],
        },
        toolbarDescription: {
          text: true,
          selectors: [".page-toolbar-mobile-description", ".page-toolbar-description"],
        },
      },
    }],
    [`discovery-${vp}`, {
      path: "/discovery",
      viewport: vp,
      delay: [
        { match: "/api/v1/discovery/reports", ms: 3000 },
        { match: "/api/v1/discovery/candidates", ms: 3200 },
      ],
      settleMs: 7500,
      shotTimes: { early: 1000, waiting: 3200, loaded: 6800 },
      loadedMark: "firstCandidateTitle",
      jumpMarks: ["streamHeading", "reportSection"],
      shots: ["waiting", "loaded"],
      marks: {
        streamHeading: {
          selectors: [".discovery-section-heading", ".discovery-loading-header"],
        },
        reportSection: { selector: ".workflow-report-workbench" },
        firstCandidateTitle: {
          text: true,
          selectors: [".discovery-candidate-copy strong a", ".discovery-candidate-copy strong"],
        },
      },
    }],
  ])),

  // ============ A5：单区失败与恢复 ============
  "a5-tags-fail": {
    path: "/podcasts",
    viewport: "390",
    blockApi: ["/api/v1/tags"],
    delay: [{ match: "/api/v1/podcasts", ms: 800 }],
    settleMs: 5000,
    loadedMark: "firstPodcastTitle",
    shots: ["waiting", "loaded"],
    marks: {
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
      tagFilter: { selector: ".podcast-library-filters" },
      pageTitle: { text: true, selectors: [".page-toolbar-mobile-copy h1", ".page-toolbar h1"] },
    },
  },
  "a5-podcasts-fail": {
    path: "/podcasts",
    viewport: "390",
    blockApi: ["/api/v1/podcasts"],
    delay: [{ match: "/api/v1/tags", ms: 600 }],
    settleMs: 5000,
    shots: ["waiting", "loaded"],
    marks: {
      errorState: { text: true, selectors: [".podcast-library-page [role=\"alert\"]"] },
      tagChip: { text: true, selectors: [".podcast-library-filter-tag:not(.is-skeleton) .podcast-library-filter-chip"] },
      pageTitle: { text: true, selectors: [".page-toolbar-mobile-copy h1", ".page-toolbar h1"] },
    },
  },

  // ============ A8：阻断字体 + 减少动态效果 ============
  "a8-fonts-390": {
    path: "/podcasts",
    viewport: "390",
    delay: [
      { match: "/api/v1/tags", ms: 3000 },
      { match: "/api/v1/podcasts", ms: 3200 },
    ],
    blockAssets: ["**/*.woff2"],
    settleMs: 7000,
    shotTimes: { waiting: 1650, loaded: 6800 },
    loadedMark: "firstPodcastTitle",
    shots: ["waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      pageTitle: { text: true, selectors: [".page-toolbar-mobile-copy h1", ".page-toolbar h1"] },
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
    },
  },
  "a8-reduced-390": {
    path: "/podcasts",
    viewport: "390",
    reducedMotion: true,
    delay: [
      { match: "/api/v1/tags", ms: 3000 },
      { match: "/api/v1/podcasts", ms: 3200 },
    ],
    settleMs: 7000,
    shotTimes: { waiting: 1650, loaded: 6800 },
    loadedMark: "firstPodcastTitle",
    shots: ["waiting", "loaded"],
    marks: {
      firstCover: {
        selectors: [
          ".podcast-library-card.is-skeleton .podcast-library-card-cover",
          ".podcast-library-card .podcast-library-card-cover",
        ],
      },
      firstPodcastTitle: { text: true, selectors: [".podcast-library-card:not(.is-skeleton) h3"] },
    },
  },

  // ============ P02（#716）：标签 / 清单 / 工作流列表 ============
  ...Object.fromEntries(["390", "1440"].flatMap((vp) => [
    [`tags-${vp}`, {
      path: "/tags",
      viewport: vp,
      delay: [{ match: "/api/v1/tags", ms: 2500 }],
      settleMs: 5000,
      shotTimes: { early: 300, waiting: 1200, loaded: 3400 },
      loadedMark: "firstTagRowReal",
      jumpMarks: ["firstTagRow", "toolbarDescription"],
      shots: ["early", "waiting", "loaded"],
      marks: {
        firstTagRow: {
          selectors: [".tag-grid .tag-card:not(.is-skeleton)", ".tag-grid .tag-card.is-skeleton"],
        },
        firstTagRowReal: { selector: ".tag-grid .tag-card:not(.is-skeleton)" },
        toolbarDescription: {
          text: true,
          selectors: [".page-toolbar-mobile-description", ".page-toolbar-description"],
        },
        pageTitle: { text: true, selectors: [".page-toolbar-mobile-copy h1", ".page-toolbar h1"] },
        toolbarActions: { selector: ".tag-toolbar-actions" },
      },
    }],
    [`collections-${vp}`, {
      path: "/collections",
      viewport: vp,
      delay: [{ match: "/api/v1/collections", ms: 2500 }],
      settleMs: 5000,
      shotTimes: { early: 300, waiting: 1200, loaded: 3400 },
      loadedMark: "firstCardReal",
      jumpMarks: ["firstCard", "headerDescription"],
      shots: ["early", "waiting", "loaded"],
      marks: {
        firstCard: {
          selectors: [
            ".collection-card:not(.is-skeleton) .collection-card-covers",
            ".collection-card.is-skeleton .collection-card-covers",
          ],
        },
        firstCardReal: { selector: ".collection-card:not(.is-skeleton) .collection-card-covers" },
        headerDescription: {
          text: true,
          selectors: [".page-toolbar-description"],
        },
        pageTitle: { text: true, selectors: [".collection-list-header h1"] },
        searchField: { selector: ".collection-search input" },
      },
    }],
    [`workflows-${vp}`, {
      path: "/workflows",
      viewport: vp,
      delay: [{ match: "/api/v1/workflows", ms: 2500 }],
      settleMs: 5000,
      shotTimes: { early: 300, waiting: 1200, loaded: 3400 },
      loadedMark: "firstRowReal",
      jumpMarks: ["firstRow", "zoneNav"],
      shots: ["early", "waiting", "loaded"],
      marks: {
        firstRow: {
          selectors: [
            ".workflow-rhythm-row:not(.is-skeleton)",
            ".workflow-rhythm-row.is-skeleton",
          ],
        },
        firstRowReal: { selector: ".workflow-rhythm-row:not(.is-skeleton)" },
        zoneNav: { selector: "[class*='zoneNav']" },
        titleMeta: {
          text: true,
          selectors: ["[class*='titleMeta']"],
        },
      },
    }],
  ])),

  // ============ P04（#718）：节目详情与单集阅读 ============
  ...Object.fromEntries(["390", "1440"].flatMap((vp) => [
    [`podcast-detail-${vp}`, {
      path: "/podcasts/1001",
      viewport: vp,
      delay: [
        { match: "/api/v1/podcasts/1001", ms: 2400 },
        { match: "/api/v1/podcasts/1001/episodes", ms: 2800 },
      ],
      settleMs: 5200,
      shotTimes: { early: 300, waiting: 1200, waitingLate: 2100, loaded: 3800 },
      loadedMark: "heroTitle",
      jumpMarks: ["heroTop", "listFirst"],
      shots: ["early", "waiting", "waitingLate", "loaded"],
      marks: {
        heroTitle: { text: true, selectors: [".podcast-reading-hero h1"] },
        heroTop: { selector: ".podcast-reading-hero" },
        listFirst: {
          selectors: [
            ".podcast-episode-list .podcast-episode-list > *:first-child, .podcast-episode-list > div:first-child",
            ".podcast-episode-list.is-skeleton > div:first-child",
          ],
        },
        backLink: { text: true, selectors: [".podcast-detail-back a"] },
      },
    }],
  ])),
  "episode-390": {
    path: "/episodes/2001",
    viewport: "390",
    delay: [
      { match: "/api/v1/consumption/episodes/2001", ms: 2400 },
      { match: "/api/v1/episodes/2001", ms: 2400 },
    ],
    settleMs: 5200,
    shotTimes: { early: 300, waiting: 1200, loaded: 3600 },
    loadedMark: "detailTitleReal",
    jumpMarks: ["pendingTop"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      detailTitle: { text: true, selectors: ["[class*='episodePage'] h1, [class*='detail'] h1, h1"] },
      pendingTop: { selector: "[class*='episodePage']" },
    },
  },

  // ============ P06（#720）：工作流详情 ============
  "workflow-detail-1440": {
    path: "/workflows/4001",
    viewport: "1440",
    delay: [{ match: "/api/v1/workflows/4001", ms: 2400 }],
    settleMs: 5000,
    shotTimes: { early: 300, waiting: 1200, loaded: 3600 },
    loadedMark: "detailNameReal",
    jumpMarks: ["panelTop", "backLink"],
    shots: ["early", "waiting", "loaded"],
    marks: {
      detailName: { text: true, selectors: [".editorial-page-toolbar h1"] },
      detailNameReal: { selector: "[class*='tabs'] button" },
      panelTop: { selector: ".workflow-detail-skeleton-panel, .workflow-detail [class*='panel']" },
      backLink: { text: true, selectors: [".podcast-detail-back a", ".page-toolbar-desktop a"] },
    },
  },

  // ============ 全站总验收：连续切页无旧提示残留 ============
  // 流程：首页→(报告)→播客→单集→清单→清单详情→Inbox→完成历史→管理→搜索
  // 每站短暂停留，检查切页后旧提示不残留（hint text 应随页面切换消失）。
  "site-sweep-1440": {
    path: "/discovery",
    viewport: "1440",
    settleMs: 9000,
    loadedMark: "finalMarker",
    jumpMarks: [],
    shots: ["loaded"],
    marks: {
      discoveryHint: { text: true, selectors: [".workflow-report-workbench.is-skeleton .editorial-loading-hint"] },
      detailHint: { text: true, selectors: [".podcast-reading-hero.is-skeleton .editorial-loading-hint"] },
      inboxHint: { text: true, selectors: ["[class*='queueGlobalHint']"] },
      finalMarker: { selector: "[class*='boardViewport']" },
      page: { text: true, selectors: ["h1"] },
    },
  },
};
