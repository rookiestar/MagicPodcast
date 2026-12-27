# #860 原节目关联核对

快照取自 SQLite 只读连接，同一条节目查询游标覆盖全部单集。下表日期按 UTC 计。未覆盖以本地缺链集减去目录内相同 GUID 的集数统计，包含时间范围内未匹配的记录。GUID 仅用来测量有无交集，真正写入须再按 #859 逐项匹配。

|节目和稳定订阅地址|Apple 候选|最近目录覆盖范围|缺链首尾|GUID 命中 / 缺链|证据与冲突|
|---|---|---|---|---|---|
|一言不合 [10](https://feeds.danlirencomedy.com/yybh.xml)|1224483812|2018-08-05 至 2026-05-21|2026-05-21 至 2026-05-21|0 / 1|WavPub 单集 GUID 路径，Apple vol.260、257 标题、发布时间、时长三项完全一致且各自唯一，单集仍须核对 GUID，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 1 期（2026-05-21 至 2026-05-21）|
|津津乐道 [21](https://feeds.daopub.com/all.xml)|1086442347|2018-11-10 至 2026-12-08|2016-02-28 至 2026-12-08|117 / 226|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 109 期（2016-02-28 至 2018-11-03）|
|All That Jazz [24](https://aezfm.meldingcloud.com/rss/program/19)|793073060|2025-08-05 至 2025-12-22|2025-08-05 至 2025-12-22|100 / 100|Apple 目录订阅地址一致|
|Round Table China [26](https://aezfm.meldingcloud.com/rss/program/11)|793040690|2026-07-31 至 2026-12-25|2025-03-21 至 2026-12-25|200 / 892|Apple 目录订阅地址一致，未覆盖 692 期（2025-03-21 至 2026-10-01）|
|The Tim Ferriss Show [27](https://rss.art19.com/tim-ferriss-show)|863897795|2023-09-07 至 2026-12-17|2014-04-18 至 2026-12-17|200 / 893|Apple 目录订阅地址一致，未覆盖 693 期（2014-04-18 至 2025-08-26）|
|科技乱炖 [36](https://feeds.daopub.com/ld.xml)|1492740686|2020-05-14 至 2026-12-17|2026-01-23 至 2026-11-29|27 / 27|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|Vibration 歪波音室 [53](https://s2.proxy.wavpub.com/vibration.xml)|1481229699|2020-01-05 至 2026-12-20|2026-01-27 至 2026-12-07|41 / 41|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|生活漫游指南 [57](https://rss.shenghuomanyou.com/shenghuomanyou.xml)|1496117594|2023-03-20 至 2026-12-21|2026-10-05 至 2026-12-21|12 / 12|Apple 目录订阅地址一致|
|RKTALLK [76](http://rss.lizhi.fm/rss/46523960.xml)|1504791054|2020-03-21 至 2026-12-27|2020-03-21 至 2022-11-17|3 / 3|Apple 目录订阅地址一致|
|Why for Jazz [88](https://proxy.wavpub.com/whyforjazz.xml)|1523684680|2020-04-20 至 2026-12-23|2026-01-28 至 2026-11-26|20 / 20|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|日知录 [89](https://feed.xyzfm.space/6fqtp9h4u8vm)|1527514372|2020-08-10 至 2026-12-24|2026-11-25 至 2026-11-25|0 / 1|Apple 目录订阅地址一致，订阅源声明小宇宙节目主页，第 115、116 期标题及时长相同，音频地址与时间冲突，单集匹配跳过，未覆盖 1 期（2026-11-25 至 2026-11-25）|
|啊！是猫咪呀 [115](https://proxy.wavpub.com/ahsmmy.xml)|1554436397|2021-02-19 至 2026-12-03|2026-03-23 至 2026-12-03|4 / 4|Apple 目录订阅地址一致|
|后互联网时代的乱弹 [191](https://proxy.wavpub.com/pie.xml)|1612014744|2023-02-19 至 2026-12-26|2026-10-25 至 2026-12-26|10 / 10|Apple 目录订阅地址一致，小宇宙 236–239、241–244 期音频、标题、发布时间、时长一致|
|B面折叠 [377](https://proxy.wavpub.com/meaframework.xml)|1726337568|2024-01-18 至 2026-03-20|2026-03-20 至 2026-03-20|1 / 1|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|什么电苔｜认真调侃电影 [498](https://feeds.smfm2016.com/smfm.xml)|1382690180|2024-02-15 至 2026-12-16|2026-10-16 至 2026-12-10|8 / 8|Apple 目录订阅地址一致|
|Planet Money [499](https://feeds.npr.org/510289/podcast.xml)|290783428|2025-02-07 至 2026-12-25|2025-07-18 至 2026-07-21|3 / 3|Apple 目录订阅地址一致|
|津津有味 [505](https://feeds.daopub.com/jjyw.xml)|1517042753|2020-06-01 至 2026-12-12|2020-06-01 至 2026-12-12|140 / 142|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 2 期（2024-04-14 至 2025-01-27）|
|野点(((Outliers Radio))) [518](http://rss.lizhi.fm/rss/63014419.xml)|1572763673|2023-02-19 至 2026-12-20|2021-06-16 至 2023-06-11|1 / 11|Apple 目录订阅地址一致，未覆盖 10 期（2021-06-16 至 2022-10-16）|
|佐治亚小帅｜北美华人故事访谈 [524](https://proxy.wavpub.com/xiaoshuaifm.xml)|1591860301|2021-06-22 至 2026-11-05|2021-06-22 至 2026-11-05|106 / 108|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 2 期（2022-10-29 至 2022-11-15）|
|开源面对面 [525](https://feeds.osf2f.net/osf2f.xml)|1587487089|2021-09-24 至 2026-02-08|2021-09-24 至 2026-02-08|47 / 50|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 3 期（2022-01-17 至 2022-03-15）|
|记者下班 [526](https://feeds.daopub.com/ythys.xml)|1594155052|2021-11-08 至 2026-12-15|2021-11-08 至 2026-11-17|139 / 142|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 3 期（2023-06-13 至 2023-09-03）|
|太男了｜自我成长 生活观察 [527](https://proxy.wavpub.com/men-in-deep.xml)|1594488364|2023-02-07 至 2026-12-23|2021-11-09 至 2026-12-09|198 / 273|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，旧 /breakpod/ 样本 404，排除，未覆盖 75 期（2021-11-09 至 2023-08-15）|
|毕业进化录 [584](https://proxy.wavpub.com/graduation.xml)|1744805485|2024-05-05 至 2026-12-13|2024-05-05 至 2026-12-13|123 / 123|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|不太保险 [592](https://proxy.wavpub.com/noninsurance.xml)|1753167574|2024-06-17 至 2026-12-20|2024-06-17 至 2026-12-13|135 / 135|Apple 目录订阅地址一致，WavPub 单集 GUID 路径，WavPub 只允许 hosting.wavpub.cn 下相同站点路径|
|Web 爱听 [654](https://proxy.wavpub.com/iting-webworker.xml)|1586927144 待定|2021-09-22 至 2026-12-24|2026-01-12 至 2026-03-26|0 / 37|WavPub 单集 GUID 路径，Apple 1586927144 订阅源不同且缺少共同单集，跳过，WavPub 只允许 hosting.wavpub.cn 下相同站点路径，未覆盖 37 期（2026-01-12 至 2026-03-26）|

## 归属验证与样例

以 Apple 公开目录 https://itunes.apple.com/lookup?id={编号}&country=cn&media=podcast&entity=podcastEpisode&limit=200 的节目 feedUrl 逐字比对。18 档已有编号全部同源。其余七档按节目名查询 Apple 中国区公开目录，Why for Jazz、什么电苔、佐治亚小帅、开源面对面、记者下班五档同源。一言不合来自不同托管平台，vol.260、vol.257 两集在两侧均为唯一标题，分别核对到 2026-05-21 16:00:00 UTC / 5477 秒、2025-05-08 16:00:00 UTC / 14457 秒。Web 爱听候选 Web Worker 的 109 条公开记录与 37 条库内记录标题、GUID、音频均无交集，跳过。

小宇宙 https://www.xiaoyuzhoufm.com/podcast/6252b281d32de5100e54352d 公开页 15 期（2026-08-23 至 2026-12-18）与原订阅音频全地址、标题、发布时间及时长逐一相同。包含第 236–239、241–244 期。公开列表未覆盖第 240、245 期。Apple 1612014744 同源。日知录直接取订阅源声明的主页，小宇宙公开页 2025-11-14 至 2026-12-24，单集证据不足的跳过。

WavPub 核对方式：对每档每条 GUID 站点路径取最新空链接样本，发出不跟随跳转的 GET，仅接受 HTTPS hosting.wavpub.cn 同站同路径下的单集地址。14 档均有同站点子路径 301。太男了旧 /breakpod/ 样本 404 且现主页属于《返璞归真》，已排除；/yuesheng/ 有效。逐集还须复核标题。

## 两档历史归档

- [Round Table China 订阅目录](https://aezfm.meldingcloud.com/rss/program/11) 返回 400 期（2026-03-13 至 2026-12-25），有 400 个 GUID 与本地缺链集相交。官方 [节目页](https://radio.cgtn.com/podcast/column/ezfm/Round-Table-China/11) 客户端使用 historyList，公开静态 programId11_category1_page{n}.json 1–5 页实测每页 20 期，覆盖 2026-10-01 至 2026-12-25，第 6 页起抽测访问失败。以订阅目录核算，仍有 492 期未覆盖（2025-03-21 起）。
- [The Tim Ferriss Show 官方归档](https://tim.blog/wp-json/wp/v2/posts?search=Tim%20Ferriss%20Show&per_page=100&_fields=link,date,title&page=1) 参数 page=1 至 17，实取 1,661 篇文章，含节目文字稿和普通博文。限定播客开播后，排除文字稿后，单集编号命中本地缺链 790 个不同期号（文章日期 2014-04-22 到 2026-12-17，剩余 103 条记录须另行甄别）。Apple 另有 200 期。编号只用于定位候选。

## 归档用于补链的条件

Round Table China 的公开历史列表能核对音频和节目，返回的节目地址为图片，未提供可直接打开的单集详情地址。保留 Apple 的逐期匹配结果，未覆盖部分继续留空。

The Tim Ferriss Show 的官方文章要求单集正文中有对应的网页链接。仅接受 tim.blog 的年月日单集路径，排除逐字稿。把订阅标题开头的期号与归档标题末尾的期号分别取出比较，再核对完整标题。地址、期号和标题均一致且唯一才采用。按本次快照重放 17 页，57 期符合条件，其中 46 期原预览留空，11 期原预览选中了 Apple。所有变化均发生在预览阶段，已保存的链接继续保留。

## 复核

将同一游标中的节目订阅、抓取来源、导入编号与现库只读重查比较。通过替换订阅地址、重复候选、同名和无共集样例验证严格归属。
