package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const siteOrigin = "https://goodicc.shop"
const seoLastMod = "2026-12-31"

// SEOLibrary holds public metadata rendered into /libraries/ for users and search engines.
type SEOLibrary struct {
	Name          string
	Version       string
	Header        string
	Category      string
	Sentence      string
	Architectures []string
}

// HandlerOptions configures optional live data providers for server-rendered SEO pages.
type HandlerOptions struct {
	LibrariesProvider func() []SEOLibrary
}

type seoFAQ struct {
	Q string
	A string
}

type seoPageSpec struct {
	Slug        string // e.g. "/arduino-online/"
	NavLabel    string
	Title       string
	H1          string
	Badge       string
	Lead        string
	Description string
	Keywords    string
	CTALabel    string
	CTAHref     string
	AltCTALabel string
	AltCTAHref  string
	Priority    string
	BodyHTML    string
	FAQs        []seoFAQ
}

var seoPages = []seoPageSpec{
	{
		Slug:        "/arduino-online/",
		NavLabel:    "Arduino 在线编译",
		Title:       "Arduino 在线编译与网页烧录 IDE（Uno / Nano / Mega 免安装） - CK Arduino Studio",
		H1:          "Arduino 在线编译与网页烧录 IDE（免安装网页版）",
		Badge:       "Arduino AVR · 云端秒编 · WebSerial 直刷",
		Lead:        "无需在电脑安装 Arduino IDE，也无需折腾编译器与板卡支持包。打开 Chrome / Edge 浏览器，在线编写 Arduino C++ 或拖拽积木，2~3 秒云端编译出经过 SHA-256 验签的 .hex 固件，直接通过 USB 一键烧录到 Arduino Uno、Nano、Mega 2560。",
		Description: "免费免安装 Arduino 在线编译与网页烧录 IDE。支持 Arduino Uno R3、Arduino Nano（含新旧 Bootloader 115200/57600 波特率）、Arduino Mega 2560 云端秒编、Chrome/Edge WebSerial 直刷、串口监视器、140+ 常用库及标准 Arduino 源码 ZIP 导入导出。",
		Keywords:    "Arduino在线编译,Arduino网页版IDE,Arduino在线IDE,Arduino Uno在线编译,Arduino Nano网页烧录,Arduino Mega 2560烧录,免安装Arduino,Arduino云编译,WebSerial烧录Arduino,CH340在线烧录",
		CTALabel:    "立即在线编译 Arduino Uno →",
		CTAHref:     "/?board=arduino:avr:uno",
		AltCTALabel: "打开 Arduino Nano 开发环境",
		AltCTAHref:  "/?board=arduino:avr:nano",
		Priority:    "0.9",
		BodyHTML: `
<section class="card">
  <h2>为什么选择网页版 Arduino 在线编译？</h2>
  <div class="grid-3">
    <div class="feat"><h3>零安装，3 秒开写</h3><p>机房电脑、学校实验室、轻薄本或新装系统无需下载数百 MB 的本地 IDE 与工具链，打开网页即自带默认模板与 140+ 常用库。</p></div>
    <div class="feat"><h3>云端秒级编译 + 验签</h3><p>服务端采用预编译核心与动态头文件加速，常规 AVR 工程 1~3 秒完成编译，自动统计 Flash / RAM 占用并校验 SHA-256。</p></div>
    <div class="feat"><h3>浏览器一键直刷 + 串口调试</h3><p>内置纯前端 STK500v1 / STK500v2 协议，支持芯片签名核对、DTR/RTS 自动复位、115200/57600 波特率切换与实时串口监视器。</p></div>
  </div>
</section>
<section class="card">
  <h2>已支持的 Arduino AVR 开发板与烧录规格</h2>
  <div class="table-wrap">
    <table>
      <thead><tr><th>开发板</th><th>主控芯片</th><th>网页直接烧录</th><th>引导程序 / 波特率</th><th>直达链接</th></tr></thead>
      <tbody>
        <tr><td><strong>Arduino Uno R3</strong></td><td>ATmega328P (32 KB Flash / 2 KB RAM)</td><td>支持（STK500v1）</td><td>Optiboot · 115200</td><td><a href="/?board=arduino:avr:uno">打开 Uno</a></td></tr>
        <tr><td><strong>Arduino Nano</strong></td><td>ATmega328P / ATmega168</td><td>支持（STK500v1）</td><td>新引导 115200 · 旧引导 57600</td><td><a href="/?board=arduino:avr:nano">打开 Nano</a></td></tr>
        <tr><td><strong>Arduino Mega 2560</strong></td><td>ATmega2560 (256 KB Flash / 8 KB RAM)</td><td>支持（STK500v2 + 逐字节回读校验）</td><td>STK500v2 · 115200</td><td><a href="/?board=arduino:avr:mega">打开 Mega</a></td></tr>
      </tbody>
    </table>
  </div>
</section>
<section class="card">
  <h2>3 步完成 Arduino 网页编译与烧录</h2>
  <ol class="steps">
    <li><strong>选择开发板与编写代码</strong>：顶部选择 Arduino Uno / Nano / Mega（Nano 可在「配置」中切换新旧 Bootloader），支持多文件 <code>.ino + .h + .cpp</code> 与标准 Arduino <code>.zip</code> 导入导出。</li>
    <li><strong>点击「编译」云端构建</strong>：几秒内返回编译日志、Flash/RAM 占用百分比与已验签 <code>.hex</code> 固件，报错自动定位行号。</li>
    <li><strong>点击「烧录」一键写入</strong>：用 USB 数据线连接开发板，选择对应串口（如 CH340 / Uno），等待 1~2 秒即可完成写入并切到「串口监视器」查看输出。</li>
  </ol>
</section>`,
		FAQs: []seoFAQ{
			{Q: "Arduino Nano 国产 CH340 开发板可以直接在网页烧录吗？", A: "可以。电脑端安装好 CH340 驱动后使用 Chrome 或 Edge 打开本站即可直接烧录；若遇到同步失败，可在「配置」里切换处理器为 ATmega328P (Old Bootloader, 57600 baud)，并确认 D0/D1 引脚未接蓝牙/语音等串口外设。"},
			{Q: "网页版支持多文件工程（.ino + .h + .cpp）以及和桌面 Arduino IDE 互通吗？", A: "完全支持。左侧「我的文件」可新建、导入多个 .ino/.h/.hpp/.c/.cpp 文件，也支持直接拖入本地工程文件夹或 .zip 压缩包；在「项目 → 导出源码 ZIP」可按桌面版 Arduino IDE 标准目录导出，解压即开。"},
			{Q: "免登录模式下我的代码会丢吗？", A: "不会。你的工程会自动保存在本机浏览器的 IndexedDB 中；更换电脑或清理浏览器缓存前，可以一键导出 .zip 源码包或 .ckproj.json 完整备份。"},
		},
	},
	{
		Slug:        "/esp32-online/",
		NavLabel:    "ESP32 在线编译",
		Title:       "ESP32 在线编译与网页烧录 IDE（ESP32 / S3 / C3 / C5 / C6 双内核） - CK Arduino Studio",
		H1:          "ESP32 在线编译与 WebSerial 网页烧录 IDE",
		Badge:       "ESP32 全系列 · Core 3.3.13 / 4.0.0 双内核 · 免安装",
		Lead:        "告别动辄数 GB 的 ESP32 开发板支持包与漫长下载失败。在线支持 ESP32、ESP32-S2、ESP32-S3、ESP32-C3、ESP32-C5、ESP32-C6 全系列云端秒级编译，支持 Core 3.3.13 与 4.0.0 热切换、完整菜单配置（Flash / PSRAM / 分区表 / USB CDC）以及浏览器 esptool 直连烧录。",
		Description: "免费免安装 ESP32 在线编译与网页烧录平台。支持 ESP32、ESP32-S3、ESP32-C3、ESP32-C5、ESP32-C6、ESP32-S2，支持 Arduino-ESP32 3.3.13 / 4.0.0 双内核热切、PSRAM/分区表/USB CDC 完整配置、140+ 常用库与浏览器一键烧录 merged.bin。",
		Keywords:    "ESP32在线编译,ESP32网页烧录,ESP32-S3在线编译,ESP32-C3在线编译,ESP32-C6在线编译,ESP32-C5,ESP32在线IDE,ESP32 WebSerial烧录,ESP32云编译,Arduino ESP32双内核,esptool网页版",
		CTALabel:    "立即在线编译 ESP32-S3 →",
		CTAHref:     "/?board=esp32:esp32:esp32s3",
		AltCTALabel: "打开 ESP32 Classic / C3",
		AltCTAHref:  "/?board=esp32:esp32:esp32",
		Priority:    "0.9",
		BodyHTML: `
<section class="card">
  <h2>全面覆盖 ESP32 全系列芯片与双内核</h2>
  <div class="table-wrap">
    <table>
      <thead><tr><th>芯片型号</th><th>架构</th><th>可选内核版本</th><th>常用板卡菜单配置</th><th>立即使用</th></tr></thead>
      <tbody>
        <tr><td><strong>ESP32 Dev Module</strong></td><td>Xtensa LX6 双核</td><td>Core 3.3.13 / 4.0.0</td><td>Flash 大小/模式/频率、分区表、PSRAM、主频、核分配</td><td><a href="/?board=esp32:esp32:esp32">打开 ESP32</a></td></tr>
        <tr><td><strong>ESP32-S3 Dev Module</strong></td><td>Xtensa LX7 双核</td><td>Core 3.3.13 / 4.0.0</td><td>OPI/QSPI PSRAM、USB CDC On Boot、Flash 4M~32M、分区表</td><td><a href="/?board=esp32:esp32:esp32s3">打开 ESP32-S3</a></td></tr>
        <tr><td><strong>ESP32-C3 Dev Module</strong></td><td>RISC-V 单核</td><td>Core 3.3.13 / 4.0.0</td><td>USB CDC On Boot、Flash 4M/8M、分区表、调试级别</td><td><a href="/?board=esp32:esp32:esp32c3">打开 ESP32-C3</a></td></tr>
        <tr><td><strong>ESP32-C6 Dev Module</strong></td><td>RISC-V Wi-Fi 6 / Zigbee</td><td>Core 3.3.13 / 4.0.0</td><td>USB CDC On Boot、ZigbeeMode、分区表、Flash 模式</td><td><a href="/?board=esp32:esp32:esp32c6">打开 ESP32-C6</a></td></tr>
        <tr><td><strong>ESP32-C5 Dev Module</strong></td><td>RISC-V 双频 Wi-Fi 6</td><td>Core 3.3.13 / 4.0.0</td><td>PSRAM、USB CDC On Boot、MatterNetwork、分区表</td><td><a href="/?board=esp32:esp32:esp32c5">打开 ESP32-C5</a></td></tr>
        <tr><td><strong>ESP32-S2 Dev Module</strong></td><td>Xtensa LX7 单核</td><td>Core 3.3.13 / 4.0.0</td><td>PSRAM、USB CDC/MSC/DFU、分区表、主频</td><td><a href="/?board=esp32:esp32:esp32s2">打开 ESP32-S2</a></td></tr>
      </tbody>
    </table>
  </div>
</section>
<section class="card">
  <h2>专为 ESP32 打造的云端编译加速与交付</h2>
  <div class="grid-3">
    <div class="feat"><h3>分体链接 + 动态头文件加速</h3><p>常见 Wi-Fi / WebServer / OLED / BLE 工程云端 2~5 秒完成编译并自动打包包含引导程序、分区表与应用的完整 <code>firmware.merged.bin</code>。</p></div>
    <div class="feat"><h3>双内核一键热切</h3><p>遇到老项目依赖 ESP32 Core 3.x API 或新项目需要 Core 4.0.0 特性？顶部直接下拉切换内核，两套环境与缓存完全隔离。</p></div>
    <div class="feat"><h3>浏览器 esptool 一键刷机</h3><p>自动识别芯片型号防错刷，支持最高 921600 波特率高速烧录、全片擦除（Erase Flash）与烧录后硬件复位。</p></div>
  </div>
</section>`,
		FAQs: []seoFAQ{
			{Q: "ESP32-S3 / ESP32-C3 / ESP32-C6 烧录成功后串口监视器没有打印怎么办？", A: "如果电脑直接连的是开发板芯片原生 USB 口（而非外部 CH340/CP2102 口），点击顶部「配置」打开 USB CDC On Boot = Enabled 后重新编译烧录，Serial.println() 即可正常输出。"},
			{Q: "云端下载的 ESP32 固件可以直接用官方 Flash Download Tool 烧录吗？", A: "可以。本站产出的固件为 0x0 偏移的完整合并包 firmware.merged.bin（含 Bootloader + Partition Table + boot_app0 + App），既支持网页一键烧录，也可下载后在任意烧录工具从地址 0x0 直接写入。"},
			{Q: "支持蓝牙 BLE、ESP-NOW、Wi-Fi、LVGL、U8g2 等重型库吗？", A: "全部预装且已实测通过，包括 NimBLE-Arduino、ESP32-BLE-Gamepad、ESP-NOW、ArduinoJson、TFT_eSPI、LVGL、U8g2、Adafruit_SSD1306、FastLED、ESP32Servo 等 140+ 常用库。"},
		},
	},
	{
		Slug:        "/arduino-blocks/",
		NavLabel:    "图形化积木编程",
		Title:       "Arduino / ESP32 网页版图形化积木编程（免安装 Mixly 风格在线工具） - CK Arduino Studio",
		H1:          "Arduino / ESP32 网页版图形化积木编程",
		Badge:       "免安装网页版 · Mixly 风格 · 积木实时转 C++",
		Lead:        "零安装打开浏览器即可拖拽积木写 Arduino 和 ESP32 程序！涵盖基础控制、引脚读写、PWM、串口、OLED 屏幕、WS2812 彩灯、舵机、超声波、DHT 温湿度、Wi-Fi、ESP-NOW 与 MQTT，支持实时查看对应 C++ 代码并一键云端编译烧录。",
		Description: "免费免安装 Arduino 与 ESP32 网页版图形化积木编程工具（Mixly / Blockly 风格）。拖拽积木实时生成标准 Arduino C++ 代码，自动适配各开发板引脚，防误删手写代码，一键云端编译并支持电脑与手机 OTG 烧录，适合创客教学与入门学习。",
		Keywords:    "Arduino图形化编程,ESP32图形化编程,网页版Mixly,在线Mixly,Blockly Arduino,Arduino积木编程,ESP32积木编程,少儿创客Arduino在线编程,免安装图形化编程",
		CTALabel:    "立即进入图形化积木模式 →",
		CTAHref:     "/?mode=blocks",
		AltCTALabel: "切换到手写代码 IDE",
		AltCTAHref:  "/",
		Priority:    "0.9",
		BodyHTML: `
<section class="card">
  <h2>兼顾入门教学与进阶过渡的积木工作台</h2>
  <div class="grid-3">
    <div class="feat"><h3>板卡引脚自动适配</h3><p>切换 Arduino Uno、Nano、ESP32、ESP32-S3 或 C3/C6 时，积木中的默认引脚、板载 LED 与外设选项自动联动适配，不再填错引脚。</p></div>
    <div class="feat"><h3>实时对照 Arduino C++</h3><p>右侧随时展开实时生成的清晰 C++ 源码，支持一键转为手写代码继续深改；积木草稿与原有手写 <code>sketch.ino</code> 独立隔离，切来切去绝不会静默覆盖代码。</p></div>
    <div class="feat"><h3>覆盖全套创客常用外设</h3><p>内置输入输出、逻辑循环、数学文本、变量数组函数、串口/I2C、超声波、DHT11/22、DS18B20、舵机、WS2812 灯带、OLED、Wi-Fi、WebServer、MQTT 与 ESP-NOW 积木。</p></div>
  </div>
</section>
<section class="card">
  <h2>非常适合学校机房与创客课堂</h2>
  <p class="prose">传统桌面图形化软件动辄占用数 GB 磁盘，机房还原卡重启后环境即丢失。使用 CK Arduino Studio 网页版积木模式，学生打开浏览器即可拖拽编程、云端秒级编译并直接刷入开发板，项目可导出 <code>.ckproj.json</code>（完整保留积木画布）或标准 Arduino <code>.zip</code> 源码带回家继续学习。</p>
</section>`,
		FAQs: []seoFAQ{
			{Q: "从手写代码点到「积木」模式看一眼，会把我原来的代码覆盖掉吗？", A: "不会。积木模式与原手写 sketch.ino 采用草稿隔离保护机制，只有你主动点击确认「用积木替换 sketch.ino」时才会覆写，随便切换查看完全安全。"},
			{Q: "图形化积木项目可以保存和分享吗？", A: "可以。在「我的项目 → 备份完整项目」导出的 .ckproj.json 文件会同时保存你的积木块画布、对应 C++ 代码和板卡型号，发给同学或换台电脑导入即可原样还原。"},
			{Q: "ESP32 的 ESP-NOW 和 Wi-Fi 积木支持哪个内核？", A: "ESP32 无线与 ESP-NOW 积木已全面适配 Arduino-ESP32 3.x 内核，切换至 Core 3.3.13 即可开箱编译烧录。"},
		},
	},
	{
		Slug:        "/mobile-otg/",
		NavLabel:    "手机 OTG 烧录",
		Title:       "手机 OTG 烧录 Arduino / ESP32 — 安卓与平板网页直连烧录工具与教程 - CK Arduino Studio",
		H1:          "安卓手机 / 平板 OTG 网页烧录 Arduino & ESP32",
		Badge:       "WebUSB 内置驱动 · 无需电脑 · 无需装 App",
		Lead:        "出门没带电脑也能改代码、编固件、刷开发板！只需一部支持 OTG 的安卓手机/平板 + 一根 OTG 数据线 + Chrome/Edge 浏览器，通过本站内置的 WebUSB 串口驱动（CH340 / CH341 / CP2102 / FT232 / USB CDC），即可直接完成编写、云端编译、烧录与串口调试。",
		Description: "安卓手机与平板 OTG 免安装网页烧录 Arduino Uno/Nano 与 ESP32 全系列教程及在线工具。内置 CH340、CH341、CP2102、FT232 与 USB CDC WebUSB 驱动，支持手机写代码、图形化积木、云端秒编、OTG 直刷与串口监视。",
		Keywords:    "手机烧录Arduino,手机OTG烧录Arduino,手机烧录ESP32,安卓OTG烧录ESP32,手机Arduino IDE网页版,WebUSB CH340,平板编程Arduino,免电脑烧录开发板",
		CTALabel:    "用手机立即打开在线 IDE →",
		CTAHref:     "/",
		AltCTALabel: "查看支持的 140+ 预装库",
		AltCTAHref:  "/libraries/",
		Priority:    "0.9",
		BodyHTML: `
<section class="card">
  <h2>各平台手机 / 平板与芯片兼容情况</h2>
  <div class="table-wrap">
    <table>
      <thead><tr><th>设备 / 系统</th><th>写代码 / 积木 / 云编译</th><th>下载固件</th><th>OTG 网页直连烧录与串口监视</th></tr></thead>
      <tbody>
        <tr><td><strong>安卓手机 / 平板（Chrome / Edge）</strong></td><td>完全支持</td><td>完全支持</td><td><strong>支持</strong>（内置 WebUSB：CH340 / CH341 / CP2102 / FT232 / CDC）</td></tr>
        <tr><td><strong>鸿蒙手机 / 平板</strong></td><td>完全支持</td><td>完全支持</td><td>取决于系统浏览器是否开放 USB 接口（可用站内「USB 诊断」一键实测）</td></tr>
        <tr><td><strong>iPhone / iPad (iOS / iPadOS)</strong></td><td>完全支持</td><td>完全支持</td><td>受苹果系统限制暂不支持有线串口直连，但可云端编译与导出项目</td></tr>
        <tr><td><strong>Windows / macOS / Linux 电脑</strong></td><td>完全支持</td><td>完全支持</td><td><strong>完整支持</strong>（原生 WebSerial + WebUSB 双通道）</td></tr>
      </tbody>
    </table>
  </div>
</section>
<section class="card">
  <h2>手机 OTG 烧录 4 步实操</h2>
  <ol class="steps">
    <li><strong>确认 OTG 线与开关</strong>：使用支持数据传输的 OTG 转接头/Type-C 双公头数据线连接开发板（部分安卓机型需在系统设置中打开「OTG 连接」开关）。</li>
    <li><strong>用 Chrome / Edge 打开 <code>goodicc.shop</code></strong>：写好代码或选好示例模板，点击「编译」等待 2~4 秒云端生成固件。</li>
    <li><strong>点击「选串口 → USB OTG 直连 (WebUSB)」</strong>：在弹出的系统 USB 授权框中勾选 CH340 / CP2102 / ESP32-S3 设备并点击连接。</li>
    <li><strong>一键「烧录」并打开串口监视器</strong>：内置驱动自动控制 DTR/RTS 复位芯片并写入固件，烧录完成后可直接在手机上看串口日志。</li>
  </ol>
</section>`,
		FAQs: []seoFAQ{
			{Q: "手机插上 Arduino Uno 或 ESP32 电源灯亮了，但网页检测不到设备怎么办？", A: "最常见原因是数据线为「仅充电线」或手机未开启系统设置里的 OTG 供电/连接开关。可在网页内打开「选串口 → USB / OTG 设备诊断」检测浏览器是否支持 WebUSB 及是否读到芯片 VID/PID。"},
			{Q: "为什么不需要在手机上安装 CH340 驱动或额外 App？", A: "CK Arduino Studio 在前端使用标准 WebUSB 实现了 CH340/CH341、CP2102、FT232 与 USB CDC 的串口通信与 DTR/RTS 复位控制，只要安卓版 Chrome / Edge 允许访问 USB 设备即可免 App 直接烧录。"},
		},
	},
	{
		Slug:        "/stm32-online/",
		NavLabel:    "STM32 在线编译",
		Title:       "STM32 在线编译与网页串口烧录（STM32F103C8T6 Blue Pill 免安装） - CK Arduino Studio",
		H1:          "STM32F103C8T6 Blue Pill 在线编译与网页烧录",
		Badge:       "STM32duino 2.12.0 · UART ISP 回读校验 · 免安装",
		Lead:        "无需安装 Keil、STM32CubeIDE 或配置复杂的 arm-none-eabi 工具链。在线基于 STM32duino Core 2.12.0 云端编译 STM32F103C8T6（Blue Pill 64 KB）Arduino 工程，支持多种优化等级（-Os/-O2/LTO）与 USB CDC 选项，并通过浏览器 WebSerial 执行片内 ROM Bootloader 串口烧录与逐页回读校验。",
		Description: "免费在线 STM32F103C8T6 Blue Pill Arduino 云端编译与网页串口烧录工具。基于 STM32duino Core 2.12.0，支持优化选项与 USB CDC 配置、WebSerial UART Bootloader 烧录与完整校验。",
		Keywords:    "STM32在线编译,STM32F103C8T6在线编译,Blue Pill在线烧录,STM32 Arduino网页版,STM32网页烧录,STM32免安装IDE",
		CTALabel:    "立即打开 STM32 Blue Pill 环境 →",
		CTAHref:     "/?board=STMicroelectronics:stm32:GenF1",
		AltCTALabel: "查看 Arduino / ESP32 环境",
		AltCTAHref:  "/arduino-online/",
		Priority:    "0.8",
		BodyHTML: `
<section class="card">
  <h2>STM32F103C8T6 Blue Pill 云编译与串口烧录要点</h2>
  <div class="grid-3">
    <div class="feat"><h3>预热好的 STM32duino 核心</h3><p>云端已预构建隔离的 STM32duino 2.12.0 核心缓存，覆盖 <code>-Os</code>、<code>-O2</code>、LTO 等常用优化配置与串口/USB 选项。</p></div>
    <div class="feat"><h3>片内 ROM 串口烧录 + 校验</h3><p>电脑端通过 USB-TTL 模块连接 PA9(TX) / PA10(RX)，将跳线帽设为 <code>BOOT0=1</code> 复位进入系统引导程序即可浏览器直刷并逐页回读校验。</p></div>
    <div class="feat"><h3>Arduino 语法快速迁移</h3><p>直接复用熟悉的 <code>pinMode</code>、<code>Wire</code>、<code>SPI</code>、<code>Servo</code>、<code>IWatchdog</code> 以及兼容架构的常用第三方库。</p></div>
  </div>
</section>`,
		FAQs: []seoFAQ{
			{Q: "STM32 Blue Pill 网页烧录需要 ST-Link 吗？", A: "不需要。使用常见 CH340/CP2102 USB 转 TTL 模块接 PA9/PA10，将板载 BOOT0 跳线切到 1 并按复位键，即可通过电脑 Chrome/Edge 的 WebSerial 直接完成擦除、写入与校验；烧完将 BOOT0 切回 0 复位即可运行。"},
			{Q: "可以下载 .bin 固件自己用 ST-Link / FlyMCU 烧录吗？", A: "可以。编译完成后点击「下载」即可获取已通过 SHA-256 验签的 0x08000000 固件 .bin 文件。"},
		},
	},
	{
		Slug:        "/libraries/",
		NavLabel:    "140+ 预装库目录",
		Title:       "预装 140+ Arduino / ESP32 常用第三方库清单（免安装直接 #include） - CK Arduino Studio",
		H1:          "预装 140+ Arduino / ESP32 常用第三方库清单",
		Badge:       "开箱即用 · 免手动装库 · 自动兼容校验",
		Lead:        "写 Arduino / ESP32 项目最耗时的就是到处找库和解决版本依赖冲突。CK Arduino Studio 已在云端预装并预编译 140+ 高频第三方库（涵盖 OLED/TFT 显示、温湿度/红外/姿态传感器、蓝牙 BLE/手柄、音频 MP3/FFT、灯带、电机与 JSON/MQTT），直接写 #include 即可秒速编译。",
		Description: "CK Arduino Studio 云端预装 140+ Arduino 与 ESP32 常用第三方库完整目录，包含 U8g2、Adafruit_SSD1306、TFT_eSPI、LVGL、FastLED、IRremote、DFRobotDFPlayerMini、NimBLE-Arduino、ESP32-BLE-Gamepad、ArduinoJson、DHT、MLX90614 等，开箱即用无需手动安装。",
		Keywords:    "Arduino常用库,ESP32常用库,U8g2在线编译,IRremote在线编译,FastLED在线编译,DFRobotDFPlayerMini,Adafruit_SSD1306,TFT_eSPI,LVGL,NimBLE-Arduino,BleGamepad,ArduinoJson,Arduino免装库",
		CTALabel:    "去在线 IDE 直接写代码 →",
		CTAHref:     "/",
		AltCTALabel: "查看 Arduino 在线编译",
		AltCTAHref:  "/arduino-online/",
		Priority:    "0.8",
		FAQs: []seoFAQ{
			{Q: "如果这里没有我项目需要的第三方库怎么办？", A: "在在线 IDE 顶部点击「申请新库」提交库名或 GitHub 链接（也可联系 QQ 1302600171），我们会尽快审核并合入云端库目录。"},
			{Q: "如果是自己写的局部头文件（如 DualRx.h、config.h、helper.cpp）怎么办？", A: "自定义头文件无需装进全局库：在 IDE 左侧「我的文件」新建或直接拖入本地文件 / .zip / 工程文件夹，即可和 sketch.ino 一起编译。"},
		},
	},
}

var fallbackHighlightLibs = []SEOLibrary{
	{Name: "U8g2", Header: "U8g2lib.h", Category: "Display", Sentence: "Monochrome LCD, OLED and eInk display driver library", Architectures: []string{"*"}},
	{Name: "Adafruit SSD1306", Header: "Adafruit_SSD1306.h", Category: "Display", Sentence: "SSD1306 OLED driver library", Architectures: []string{"*"}},
	{Name: "Adafruit GFX Library", Header: "Adafruit_GFX.h", Category: "Display", Sentence: "Core graphics library for displays", Architectures: []string{"*"}},
	{Name: "TFT_eSPI", Header: "TFT_eSPI.h", Category: "Display", Sentence: "Fast TFT LCD driver for ESP32", Architectures: []string{"esp32"}},
	{Name: "FastLED", Header: "FastLED.h", Category: "Display", Sentence: "WS2812B / addressable LED strip control library", Architectures: []string{"*"}},
	{Name: "Adafruit NeoPixel", Header: "Adafruit_NeoPixel.h", Category: "Display", Sentence: "Single-wire LED pixels and strips", Architectures: []string{"*"}},
	{Name: "IRremote", Header: "IRremote.hpp", Category: "Communication", Sentence: "Infrared remote send and receive library", Architectures: []string{"*"}},
	{Name: "DFRobotDFPlayerMini", Header: "DFRobotDFPlayerMini.h", Category: "Audio", Sentence: "DFPlayer Mini MP3 player serial driver", Architectures: []string{"*"}},
	{Name: "DHT sensor library", Header: "DHT.h", Category: "Sensors", Sentence: "DHT11 / DHT22 temperature & humidity sensors", Architectures: []string{"*"}},
	{Name: "Adafruit MLX90614 Library", Header: "Adafruit_MLX90614.h", Category: "Sensors", Sentence: "Non-contact infrared thermometer I2C driver", Architectures: []string{"*"}},
	{Name: "ArduinoJson", Header: "ArduinoJson.h", Category: "Data Processing", Sentence: "Efficient C++ JSON serialization library", Architectures: []string{"*"}},
	{Name: "PubSubClient", Header: "PubSubClient.h", Category: "Communication", Sentence: "MQTT client for Arduino and ESP32", Architectures: []string{"*"}},
	{Name: "NimBLE-Arduino", Header: "NimBLEDevice.h", Category: "Communication", Sentence: "Lightweight Bluetooth Low Energy stack for ESP32", Architectures: []string{"esp32"}},
	{Name: "ESP32-BLE-Gamepad", Header: "BleGamepad.h", Category: "Communication", Sentence: "Bluetooth LE Gamepad HID library for ESP32", Architectures: []string{"esp32"}},
	{Name: "ESP32Servo", Header: "ESP32Servo.h", Category: "Device Control", Sentence: "PWM servo driver for ESP32 series", Architectures: []string{"esp32"}},
	{Name: "arduinoFFT", Header: "arduinoFFT.h", Category: "Signal Input/Output", Sentence: "Fast Fourier Transform for audio spectrum analysis", Architectures: []string{"*"}},
}

type seoLibraryCache struct {
	provider func() []SEOLibrary
	mu       sync.Mutex
	cachedAt time.Time
	libs     []SEOLibrary
}

func (c *seoLibraryCache) list() []SEOLibrary {
	if c == nil || c.provider == nil {
		return fallbackHighlightLibs
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.libs) > 0 && time.Since(c.cachedAt) < 60*time.Second {
		return c.libs
	}
	got := c.provider()
	if len(got) == 0 {
		return fallbackHighlightLibs
	}
	sort.Slice(got, func(i, j int) bool {
		return strings.ToLower(got[i].Name) < strings.ToLower(got[j].Name)
	})
	c.libs = got
	c.cachedAt = time.Now()
	return got
}

func buildSitemapXML() []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	fmt.Fprintf(&b, "  <url>\n    <loc>%s/</loc>\n    <lastmod>%s</lastmod>\n    <changefreq>weekly</changefreq>\n    <priority>1.0</priority>\n  </url>\n", siteOrigin, seoLastMod)
	for _, p := range seoPages {
		fmt.Fprintf(&b, "  <url>\n    <loc>%s%s</loc>\n    <lastmod>%s</lastmod>\n    <changefreq>weekly</changefreq>\n    <priority>%s</priority>\n  </url>\n", siteOrigin, p.Slug, seoLastMod, p.Priority)
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}

func findSEOPage(cleanPath string) (page *seoPageSpec, redirectTo string) {
	for i := range seoPages {
		slug := seoPages[i].Slug
		noSlash := strings.TrimSuffix(slug, "/")
		if cleanPath == slug || cleanPath == slug+"index.html" {
			return &seoPages[i], ""
		}
		if cleanPath == noSlash {
			return nil, slug
		}
	}
	return nil, ""
}

func renderLibrariesSection(libs []SEOLibrary) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="card">
  <div class="lib-head">
    <h2>全部预装库目录（共 %d 个，直接 <code>#include</code> 即可编译）</h2>
    <input type="search" id="seoLibFilter" class="lib-filter" placeholder="筛选库名、头文件（如 U8g2、IRremote、BLE、DFPlayer）..." aria-label="筛选预装库" />
  </div>
  <div class="table-wrap">
    <table id="seoLibTable">
      <thead><tr><th>库名称</th><th>主头文件</th><th>版本</th><th>适用架构</th><th>说明</th></tr></thead>
      <tbody>`, len(libs))
	for _, l := range libs {
		arch := "全架构 (*)"
		if len(l.Architectures) > 0 {
			arch = strings.Join(l.Architectures, ", ")
		}
		hdr := l.Header
		if hdr == "" {
			hdr = l.Name + ".h"
		}
		ver := l.Version
		if ver == "" {
			ver = "-"
		}
		fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td><code>#include &lt;%s&gt;</code></td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(l.Name),
			html.EscapeString(hdr),
			html.EscapeString(ver),
			html.EscapeString(arch),
			html.EscapeString(l.Sentence),
		)
	}
	b.WriteString(`</tbody>
    </table>
  </div>
</section>
<script>
(function(){
  var inp = document.getElementById('seoLibFilter');
  var rows = document.querySelectorAll('#seoLibTable tbody tr');
  if (!inp) return;
  inp.addEventListener('input', function(){
    var q = inp.value.trim().toLowerCase();
    for (var i = 0; i < rows.length; i++) {
      rows[i].style.display = !q || rows[i].textContent.toLowerCase().indexOf(q) !== -1 ? '' : 'none';
    }
  });
})();
</script>`)
	return b.String()
}

func renderSEOPageHTML(p *seoPageSpec, libCache *seoLibraryCache) []byte {
	canonical := siteOrigin + p.Slug
	body := p.BodyHTML
	if p.Slug == "/libraries/" {
		body = renderLibrariesSection(libCache.list())
	}

	faqEntities := make([]map[string]any, 0, len(p.FAQs))
	for _, f := range p.FAQs {
		faqEntities = append(faqEntities, map[string]any{
			"@type": "Question",
			"name":  f.Q,
			"acceptedAnswer": map[string]any{
				"@type": "Answer",
				"text":  f.A,
			},
		})
	}
	graph := []any{
		map[string]any{
			"@type":       "WebPage",
			"@id":         canonical,
			"url":         canonical,
			"name":        p.Title,
			"description": p.Description,
			"inLanguage":  "zh-CN",
			"isPartOf": map[string]any{
				"@type": "WebApplication",
				"name":  "CK Arduino Studio",
				"url":   siteOrigin + "/",
			},
		},
		map[string]any{
			"@type": "BreadcrumbList",
			"itemListElement": []map[string]any{
				{"@type": "ListItem", "position": 1, "name": "Arduino 在线编译 IDE", "item": siteOrigin + "/"},
				{"@type": "ListItem", "position": 2, "name": p.NavLabel, "item": canonical},
			},
		},
	}
	if len(faqEntities) > 0 {
		graph = append(graph, map[string]any{
			"@type":      "FAQPage",
			"mainEntity": faqEntities,
		})
	}
	ldJSON, _ := json.Marshal(map[string]any{
		"@context": "https://schema.org",
		"@graph":   graph,
	})
	safeLD := strings.ReplaceAll(string(ldJSON), "</", `<\/`)

	var navLinks strings.Builder
	for _, np := range seoPages {
		cls := ""
		if np.Slug == p.Slug {
			cls = ` class="active"`
		}
		fmt.Fprintf(&navLinks, `<a href="%s"%s>%s</a>`, np.Slug, cls, html.EscapeString(np.NavLabel))
	}

	var faqHTML strings.Builder
	if len(p.FAQs) > 0 {
		faqHTML.WriteString(`<section class="card"><h2>常见问题（FAQ）</h2><div class="faq-list">`)
		for _, f := range p.FAQs {
			fmt.Fprintf(&faqHTML, `<details open><summary>%s</summary><p>%s</p></details>`,
				html.EscapeString(f.Q), html.EscapeString(f.A))
		}
		faqHTML.WriteString(`</div></section>`)
	}

	var altCTA string
	if p.AltCTALabel != "" && p.AltCTAHref != "" {
		altCTA = fmt.Sprintf(`<a class="btn btn-sec" href="%s">%s</a>`, html.EscapeString(p.AltCTAHref), html.EscapeString(p.AltCTALabel))
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>%s</title>
  <meta name="description" content="%s" />
  <meta name="keywords" content="%s" />
  <meta name="robots" content="index, follow, max-snippet:-1, max-image-preview:large" />
  <meta name="theme-color" content="#0d1117" />
  <link rel="canonical" href="%s" />
  <meta property="og:type" content="website" />
  <meta property="og:locale" content="zh_CN" />
  <meta property="og:site_name" content="CK Arduino Studio" />
  <meta property="og:url" content="%s" />
  <meta property="og:title" content="%s" />
  <meta property="og:description" content="%s" />
  <meta property="og:image" content="%s/static/og-cover.png" />
  <meta property="og:image:width" content="1200" />
  <meta property="og:image:height" content="630" />
  <meta name="twitter:card" content="summary_large_image" />
  <meta name="twitter:title" content="%s" />
  <meta name="twitter:description" content="%s" />
  <meta name="twitter:image" content="%s/static/og-cover.png" />
  <script type="application/ld+json">%s</script>
  <style>
    :root{--bg:#0b111b;--card:#111927;--border:#243247;--text:#e6edf3;--dim:#9fb0c7;--accent:#14b8a6;--accent2:#38bdf8;--code:#0f172a;}
    @media (prefers-color-scheme:light){:root{--bg:#f6f8fb;--card:#ffffff;--border:#dce3ee;--text:#0f172a;--dim:#475569;--accent:#0d9488;--accent2:#0284c7;--code:#f1f5f9;}}
    *{box-sizing:border-box;margin:0;padding:0;}
    body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;background:var(--bg);color:var(--text);line-height:1.7;}
    a{color:var(--accent2);text-decoration:none;}
    a:hover{text-decoration:underline;}
    .top{position:sticky;top:0;z-index:10;background:color-mix(in srgb,var(--bg) 92%%,transparent);backdrop-filter:blur(10px);border-bottom:1px solid var(--border);}
    .top-in{max-width:1060px;margin:0 auto;padding:12px 18px;display:flex;align-items:center;gap:14px;flex-wrap:wrap;justify-content:space-between;}
    .brand{display:inline-flex;align-items:center;gap:9px;font-weight:800;font-size:16px;color:var(--text);text-decoration:none!important;}
    .logo{width:28px;height:28px;border-radius:7px;background:linear-gradient(135deg,#14b8a6,#0284c7);display:inline-flex;align-items:center;justify-content:center;color:#fff;}
    .nav{display:flex;align-items:center;gap:10px;flex-wrap:wrap;font-size:13.5px;}
    .nav a{color:var(--dim);padding:4px 8px;border-radius:6px;}
    .nav a.active,.nav a:hover{color:var(--text);background:color-mix(in srgb,var(--accent) 14%%,transparent);text-decoration:none;}
    .wrap{max-width:1060px;margin:0 auto;padding:28px 18px 56px;}
    .crumb{font-size:13px;color:var(--dim);margin-bottom:14px;}
    .hero{background:linear-gradient(135deg,color-mix(in srgb,var(--accent) 12%%,var(--card)),var(--card));border:1px solid var(--border);border-radius:16px;padding:30px 28px;margin-bottom:20px;}
    .badge{display:inline-block;padding:4px 11px;border-radius:999px;font-size:12.5px;font-weight:600;color:var(--accent);background:color-mix(in srgb,var(--accent) 14%%,transparent);border:1px solid color-mix(in srgb,var(--accent) 35%%,transparent);margin-bottom:12px;}
    h1{font-size:clamp(24px,3.6vw,34px);line-height:1.28;margin-bottom:12px;letter-spacing:-.01em;}
    .lead{font-size:15.5px;color:var(--dim);max-width:860px;margin-bottom:22px;}
    .cta-row{display:flex;gap:12px;flex-wrap:wrap;}
    .btn{display:inline-flex;align-items:center;justify-content:center;padding:11px 20px;border-radius:10px;font-weight:700;font-size:14.5px;text-decoration:none!important;transition:transform .12s,opacity .15s;}
    .btn:hover{opacity:.93;transform:translateY(-1px);}
    .btn-pri{background:linear-gradient(135deg,#14b8a6,#0284c7);color:#fff;}
    .btn-sec{background:var(--card);color:var(--text);border:1px solid var(--border);}
    .card{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:22px 24px;margin-bottom:18px;}
    h2{font-size:19px;margin-bottom:14px;}
    h3{font-size:15.5px;margin-bottom:6px;color:var(--text);}
    .prose{color:var(--dim);font-size:14.5px;}
    .grid-3{display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:14px;}
    .feat{background:color-mix(in srgb,var(--bg) 55%%,var(--card));border:1px solid var(--border);border-radius:10px;padding:15px 16px;}
    .feat p{font-size:13.5px;color:var(--dim);}
    .table-wrap{overflow-x:auto;}
    table{width:100%%;border-collapse:collapse;font-size:13.5px;}
    th,td{text-align:left;padding:10px 12px;border-bottom:1px solid var(--border);vertical-align:top;}
    th{color:var(--dim);font-weight:600;white-space:nowrap;}
    code{font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:12.5px;padding:2px 6px;border-radius:5px;background:var(--code);color:var(--accent2);}
    .steps{padding-left:20px;display:flex;flex-direction:column;gap:10px;font-size:14.5px;color:var(--dim);}
    .steps strong{color:var(--text);}
    .lib-head{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px;}
    .lib-head h2{margin-bottom:0;}
    .lib-filter{width:min(360px,100%%);padding:8px 12px;border-radius:8px;border:1px solid var(--border);background:var(--bg);color:var(--text);font-size:13.5px;}
    .faq-list{display:flex;flex-direction:column;gap:10px;}
    details{border:1px solid var(--border);border-radius:10px;padding:12px 14px;background:color-mix(in srgb,var(--bg) 45%%,var(--card));}
    summary{cursor:pointer;font-weight:600;font-size:14.5px;}
    details p{margin-top:8px;font-size:13.8px;color:var(--dim);}
    footer{border-top:1px solid var(--border);padding:24px 18px 36px;color:var(--dim);font-size:13px;}
    .foot-in{max-width:1060px;margin:0 auto;display:flex;flex-direction:column;gap:12px;}
    .foot-links{display:flex;flex-wrap:wrap;gap:12px 18px;}
  </style>
</head>
<body>
  <header class="top">
    <div class="top-in">
      <a class="brand" href="/">
        <span class="logo" aria-hidden="true"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><path d="M9 1v3M15 1v3M9 20v3M15 20v3M20 9h3M20 15h3M1 9h3M1 15h3"/></svg></span>
        CK Arduino Studio
      </a>
      <nav class="nav" aria-label="专题导航">%s</nav>
      <a class="btn btn-pri" style="padding:7px 14px;font-size:13.5px;" href="/">打开在线 IDE</a>
    </div>
  </header>
  <main class="wrap">
    <nav class="crumb" aria-label="面包屑"><a href="/">首页（在线 IDE）</a> / <span>%s</span></nav>
    <article>
      <section class="hero">
        <span class="badge">%s</span>
        <h1>%s</h1>
        <p class="lead">%s</p>
        <div class="cta-row">
          <a class="btn btn-pri" href="%s">%s</a>
          %s
        </div>
      </section>
      %s
      %s
    </article>
  </main>
  <footer>
    <div class="foot-in">
      <div class="foot-links">
        <a href="/"><strong>CK Arduino Studio 在线 IDE</strong></a>
        %s
        <a href="https://github.com/ovoVHV/arduino-cloud-build-engine" target="_blank" rel="noopener">GitHub 开源仓库</a>
      </div>
      <div>CK Arduino Studio · 免安装、免登录的在线 Arduino / ESP32 / STM32 云端编译与网页烧录工具 · 反馈联系 QQ 1302600171</div>
    </div>
  </footer>
</body>
</html>`,
		html.EscapeString(p.Title),
		html.EscapeString(p.Description),
		html.EscapeString(p.Keywords),
		canonical,
		canonical,
		html.EscapeString(p.Title),
		html.EscapeString(p.Description),
		siteOrigin,
		html.EscapeString(p.Title),
		html.EscapeString(p.Description),
		siteOrigin,
		safeLD,
		navLinks.String(),
		html.EscapeString(p.NavLabel),
		html.EscapeString(p.Badge),
		html.EscapeString(p.H1),
		html.EscapeString(p.Lead),
		html.EscapeString(p.CTAHref),
		html.EscapeString(p.CTALabel),
		altCTA,
		body,
		faqHTML.String(),
		navLinks.String(),
	)
	return buf.Bytes()
}

func serveSEORoute(w http.ResponseWriter, r *http.Request, cleanPath string, libCache *seoLibraryCache) bool {
	page, redirectTo := findSEOPage(cleanPath)
	if redirectTo != "" {
		http.Redirect(w, r, redirectTo, http.StatusMovedPermanently)
		return true
	}
	if page == nil {
		return false
	}
	data := renderSEOPageHTML(page, libCache)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
	return true
}
