# Bandwidth vs Page Speed

Инструменты для лабораторной работы Л1: измерение скорости текущего
интернет-подключения, полной загрузки главной страницы сайта и построение
простой модели времени загрузки.

Основной сайт работы: `https://www.dfki.de/`. Домен начинается с `df`,
используется как стабильная европейская площадка для базовых измерений.

GitHub-репозиторий с кодом: <https://github.com/ce-fello/Bandwidth-vs-Page-Speed>

## Архитектура

- `scripts/measure_speed` измеряет downstream `C` загрузкой бинарного
  HTTPS-потока и пишет результаты в JSONL.
- `scripts/measure_page` запускает Google Chrome в headless-режиме,
  управляет им через Chrome DevTools Protocol, отключает кэш и измеряет
  размер `S`, время полной загрузки `T`, число сетевых запросов и число
  distinct origins.
- `scripts/analyze` считает средние значения, 95% доверительные
  интервалы, интервал Уэлча для `C - S/T`, параметры модели и ошибки на
  train/test-выборках.

Сырые данные и итоговый отчёт создаются в `artifacts/`. Эта директория не
предназначена для коммита: в репозитории остаются README и скрипты измерений.

## Требования

- Go 1.26+.
- Google Chrome.
- `xelatex` для сборки PDF.

На macOS путь к Chrome определяется автоматически. Если Chrome установлен в
нестандартном месте, передайте `-chrome /path/to/chrome` или задайте переменную
окружения `CHROME`.

## Быстрая проверка

```bash
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_speed -runs 1 -url 'https://speed.cloudflare.com/__down?bytes=1000000' -out /tmp/speed_smoke.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_page -url https://www.wikipedia.org/ -runs 1 -out /tmp/page_smoke.jsonl
```

## Полный прогон

```bash
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_speed -runs 10 -url 'https://speed.cloudflare.com/__down?bytes=50000000' -out artifacts/raw/speed.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_page -preset lab1 -target-runs 10 -model-runs 5 -out artifacts/raw/pages.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/analyze -speed artifacts/raw/speed.jsonl -pages artifacts/raw/pages.jsonl -out artifacts/processed/summary.json
```

## Методика

`C` измеряется как средняя скорость длинной последовательной загрузки. Для
страниц `S` считается по сумме `encodedDataLength` всех завершённых сетевых
запросов браузера, а `T` считается от начала навигации до состояния:

- `document.readyState == "complete"`;
- все изображения завершили загрузку;
- браузер сообщил событие полной загрузки страницы;
- после этого прошла короткая выдержка для поздних ресурсов.

Для статистики используются 95% t-интервалы. Различие между `C` и `S/T`
проверяется доверительным интервалом Уэлча для разности средних.

## Выборки

- Основная страница: `dfki.de`, 10 повторов.
- Train: `dfki.de`, `wikipedia.org`, `python.org`, `example.com`.
- Test: `rust-lang.org`, `kernel.org`, `iana.org`.

Модель дополнительной части:

```text
T_hat = alpha + beta1 * (S / C) + beta2 * N + beta3 * O
```

где `N` — число сетевых запросов, `O` — число distinct origins. Параметры
оцениваются только на обучающей выборке; тестовые сайты используются только для
проверки качества.
