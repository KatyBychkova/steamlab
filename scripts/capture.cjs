const fs = require("node:fs/promises");
const path = require("node:path");
const { chromium } = require("playwright");

const root = path.join(__dirname, "..", "evidence");
const pictures = path.join(root, "screenshots");
const makePath = (name) => path.join(pictures, name + ".png");
const log = (name) => fs.readFile(path.join(root, name), "utf8");
const esc = (value) => value.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");

async function terminal(page, name, command, content) {
    await page.setViewportSize({ width: 1370, height: 740 });
    await page.setContent(`<!doctype html><meta charset="utf-8"><style>
    body{margin:0;background:#111b2b;color:#eff4fa;padding:24px 28px;font:18px Consolas,monospace}
    main{border-top:5px solid #3ac3a8;padding:22px 10px 4px} header{color:#7ee1d0}
    pre{margin:20px 0 0;white-space:pre-wrap;overflow-wrap:anywhere;font:16px/1.39 Consolas,monospace}
    </style><main><header>${esc(command)}</header><pre>${esc(content.trim())}</pre></main>`);
    await page.locator("body").screenshot({ path: makePath(name) });
}

async function web(page, name, url, title) {
    await page.setViewportSize({ width: 1510, height: 960 });
    const response = await page.goto(url, { waitUntil: "domcontentloaded", timeout: 25000 });
    if (!response.ok()) throw new Error(`${url}: HTTP ${response.status()}`);
    await page.getByText(title, { exact: false }).first().waitFor({ timeout: 18000 });
    await new Promise((resolve) => setTimeout(resolve, 2700));
    const height = name.includes("grafana") ? 760 : name.includes("alertmanager") ? 565 : 850;
    await page.screenshot({ path: makePath(name), clip: { x: 0, y: 0, width: 1510, height }, animations: "disabled" });
}

function hpaExcerpt(text) {
    const rows = text.split(/\r?\n/);
    const samples = [];
    for (let i = 0; i < rows.length; i++) {
        if (!/^2026-/.test(rows[i])) continue;
        const row = rows.slice(i + 1, i + 4).find((line) => /^streamlab\s+Deployment\//.test(line));
        if (row) samples.push([rows[i].slice(11, 19), row.match(/cpu:\s*([^ ]+)/)?.[1], row.trim().split(/\s+/).at(-2)]);
    }
    return ["Время (МСК)   CPU / цель      Реплики",
        ...samples.slice(0, 15).map(([time, cpu, count]) => `${time}      ${cpu.padEnd(16)} ${count}`)
    ].join("\n");
}

function locustExcerpt(text) {
    const lines = text.split(/\r?\n/);
    const output = lines.filter((line) => /^(Type\s+Name|\s*Aggregated\s+\d|Response time percentiles|\d+\s+POST POST)/.test(line));
    return output.map((line) => line.trim().replace(/ {2,}/g, "    ")).join("\n");
}

async function main() {
    await fs.mkdir(pictures, { recursive: true });
    const browser = await chromium.launch({
        executablePath: process.env.STREAMLAB_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe",
        headless: true,
        args: ["--disable-gpu"],
    });
    let failed = false;
    try {
        const page = await browser.newPage();
        const captures = [];
        if (process.argv.includes("--web")) {
            const testLog = await log("load-500-final.txt").catch(() => log("load-500.txt"));
            const start = Date.parse(testLog.split(" ")[0]);
            const range = `from=${start - 20000}&to=${Math.min(Date.now(), start + 310000)}&kiosk`;
            captures.push(
                ["10-grafana-api", () => web(page, "10-grafana-api", `http://127.0.0.1:13000/d/streamlab-api?${range}`, "API · запросов в секунду")],
                ["11-grafana-anomalies", () => web(page, "11-grafana-anomalies", `http://127.0.0.1:13000/d/streamlab-anomalies?${range}`, "Аномальные наблюдения в минуту")],
                ["08-prometheus", () => web(page, "08-prometheus", "http://127.0.0.1:19090/targets?search=streamlab", "streamlab")],
                ["09-alertmanager", () => web(page, "09-alertmanager", "http://127.0.0.1:19093/#/alerts", "StreamAnomaliesHigh")]
            );
        }
        if (process.argv.includes("--terminal")) {
            const items = [
                ["01-kubernetes", "kubectl -n streamlab get pods,ingress,hpa -o wide", "01-kubernetes.txt", (s) => s],
                ["02-go-tests", "go test -v -count=1 ./...", "02-go-tests.txt", (s) => s],
                ["03-image", "docker build / docker image inspect / kind load docker-image", "03-docker-build-cache.txt", (s) => s.split(/\r?\n/).slice(-10).join("\n")],
                ["04-hpa", "kubectl -n streamlab get hpa streamlab", "04-hpa-final.txt", hpaExcerpt],
                ["05-http", "kubectl exec deploy/locust-runner -- python /scenarios/verify.py", "05-http-smoke.json", (s) => {
                    const r = JSON.parse(s.replace(/^\uFEFF/, ""));
                    return JSON.stringify({
                        endpoint: r.endpoint, empty: r.empty, invalid: r.invalid,
                        sequence: r.first_complete_window.sequence, baseline_size: r.first_complete_window.baseline_size,
                        anomaly: r.first_complete_window.anomaly, next_cpu_forecast: r.first_complete_window.next_cpu_forecast,
                        cache_states: r.cache_states.join(" -> "), sequence_after_invalidation: r.sequence_after_invalidation,
                    }, null, 2);
                }],
                ["06-hpa-events", "kubectl -n streamlab describe hpa streamlab", "06-hpa-final.txt", (s) => s.split(/\r?\n/).slice(-15).join("\n")],
                ["16-kubernetes-four", "kubectl -n streamlab get pod -l app=streamlab -o wide", "16-kubernetes-four.txt", (s) => s],
                ["07-pprof", "go tool pprof -top -nodecount=14 evidence/cpu.pprof", "07-pprof-top.txt", (s) => s],
                ["12-load-500", "Locust · 500 целевых запросов/с · 5 минут", "load-500-final.txt", locustExcerpt],
                ["13-load-capacity", "Locust · проверка пропускной способности", "load-1200.txt", locustExcerpt],
                ["14-load-service", "Locust · 500 запросов/с напрямую через Service", "load-500-service.txt", locustExcerpt],
                ["15-cache-local", "Попарное сравнение GET через Service", "28-cache-local-service.json", (s) => {
                    const r = JSON.parse(s.replace(/^\uFEFF/, ""));
                    return JSON.stringify({
                        pairs: r.pairs, mode: r.mode,
                        bypass_mean_ms: r.off.mean_ms, cached_mean_ms: r.on.mean_ms,
                        mean_reduction_percent: r.mean_reduction_percent,
                    }, null, 2);
                }],
            ];
            for (const [name, command, filename, excerpt] of items) {
                captures.push([name, async () => terminal(page, name, command, excerpt(await log(filename)))]);
            }
        }
        for (const [name, capture] of captures) {
            try {
                await capture();
                process.stdout.write(name + "\n");
            } catch (error) {
                failed = true;
                process.stderr.write(`${name}: ${error.message}\n`);
            }
        }
    } finally {
        await browser.close();
    }
    if (failed) process.exitCode = 1;
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
