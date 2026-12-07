# Kafka 本地复现手册（食堂版）

配合 [learning-map.md](learning-map.md) 第 5 节的「Kafka 常见问题（食堂版）」使用。
本文是**能重跑的实验记录**：命令 + 真实输出 + 结论，全部在 2026-12-07 单节点本地环境实测。

## 0. 实验环境

| 项 | 值 |
|---|---|
| 版本 | Apache Kafka 3.9.0，官方镜像 `apache/kafka:3.9.0` |
| 模式 | 单节点 KRaft（broker + controller），无 ZooKeeper |
| 地址 | `localhost:9092` |
| 数据 | 容器内；`docker rm` 后清空 |

> 2026-12-07 起本地改用 Docker 镜像，之前手动下载解压的 `tmp/kafka/` tarball 已删除。
> 下面的实验命令按当时的 `bin/kafka-*.sh` 记录；用 Docker 时在命令前加
> `docker exec kafka-lab /opt/kafka/bin/`，例如：
>
> ```bash
> docker exec kafka-lab /opt/kafka/bin/kafka-topics.sh \
>   --bootstrap-server localhost:9092 --list
> ```

启动与停止：

```bash
docker run -d --name kafka-lab -p 9092:9092 \
  -e KAFKA_NODE_ID=1 \
  -e KAFKA_PROCESS_ROLES=broker,controller \
  -e KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093 \
  -e KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://localhost:9092 \
  -e KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER \
  -e KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093 \
  -e KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1 \
  -e KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR=1 \
  -e KAFKA_TRANSACTION_STATE_LOG_MIN_ISR=1 \
  -e KAFKA_NUM_PARTITIONS=3 \
  apache/kafka:3.9.0

# 确认（出现 Kafka Server started）
docker logs -f kafka-lab

# 建项目用的 topic
docker exec kafka-lab /opt/kafka/bin/kafka-topics.sh --bootstrap-server localhost:9092 \
  --create --topic video.transcode.jobs --partitions 3 --replication-factor 1
docker exec kafka-lab /opt/kafka/bin/kafka-topics.sh --bootstrap-server localhost:9092 \
  --create --topic video.transcode.dlq --partitions 1 --replication-factor 1

# 停止 / 删除（删除后数据全没）
docker stop kafka-lab
docker rm kafka-lab
```

概念对照：

| Kafka | 食堂 |
|---|---|
| topic | 食堂 |
| partition | 打饭窗口 |
| offset | 窗口前的排队号 |
| key | 决定排哪个窗口（同一个 key 永远同一窗口） |
| consumer group | 这一班阿姨，共用一套书签 |
| lag | 窗口前还剩几个人 |
| 提交 offset | 阿姨在本子上记「打到第几号了」 |

## 1. 分区与顺序

```bash
bin/kafka-topics.sh --bootstrap-server localhost:9092 \
  --create --topic lab --partitions 3 --replication-factor 1

printf 'key1:a\nkey1:b\nkey2:c\n' | bin/kafka-console-producer.sh \
  --bootstrap-server localhost:9092 --topic lab \
  --property parse.key=true --property key.separator=:

bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 --topic lab \
  --from-beginning --timeout-ms 5000 \
  --property print.key=true --property print.partition=true --property print.offset=true
```

输出：

```text
Partition:2  Offset:0  key1  a
Partition:2  Offset:1  key1  b
Partition:2  Offset:2  key2  c
```

**结论**：同一个 key 经过哈希固定落到同一分区，分区内 offset 递增，所以同 key 有序。
key1 / key2 只是碰巧都哈希到 2 号分区。

## 2. lag（积压）

消费组停在 max offset=3 后，再生产 5 条：

```bash
bin/kafka-consumer-groups.sh --bootstrap-server localhost:9092 \
  --describe --group lab-g
```

```text
PARTITION  CURRENT-OFFSET  LOG-END-OFFSET  LAG
0          0               0               0
1          0               2               2
2          3               6               3
```

`LAG = LOG-END-OFFSET - CURRENT-OFFSET`，总积压 5。
同一组消费者再启动（不加 `--from-beginning`）会从**已提交 offset** 继续，消费完 lag 归零：

```text
Partition:1  Offset:0  key3  g
Partition:1  Offset:1  key3  h
Partition:2  Offset:3  key1  d
Partition:2  Offset:4  key1  e
Partition:2  Offset:5  key2  f
```

**结论**：书签决定从哪读；lag 是「还没读的行数」，不是错误。

## 3. 同组竞争消费者

topic `lab2` 3 分区，同一 group 起两个 console consumer：

```bash
bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 \
  --topic lab2 --group lab-g2 --from-beginning \
  --property print.partition=true --property print.offset=true
```

```text
消费者 A：Partition:2  Offset:0
消费者 B：Partition:0  Offset:0,1；Partition:1  Offset:0,1,2
```

组内分区归属：

```text
PARTITION 0 → 消费者 B
PARTITION 1 → 消费者 B
PARTITION 2 → 消费者 A
```

**结论**：一个分区同一时刻只属于组内一个消费者；3 分区 2 消费者 = 2+1 分摊。
**并行度上限 = 分区数**，消费者再多也只能闲着。

## 4. 重复消费（offset 回拨重放）

把 `lab-g2` 的书签倒回最早，再读一次：

```bash
bin/kafka-consumer-groups.sh --bootstrap-server localhost:9092 \
  --group lab-g2 --topic lab2 --reset-offsets --to-earliest --execute

bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 \
  --topic lab2 --group lab-g2 --timeout-ms 5000 \
  --property print.key=true --property print.partition=true --property print.offset=true
```

```text
Partition:0  Offset:0  k2  2
Partition:0  Offset:1  k5  5
Partition:2  Offset:0  k1  1
Partition:1  Offset:0  k3  3
Partition:1  Offset:1  k4  4
Partition:1  Offset:2  k6  6
```

同一批消息**第二次被处理**。
**结论**：Kafka 不知道上游处理过没有，重复只能靠数据库条件更新幂等消化。

## 5. rebalance（消费者退出）

两个消费者同组 `lab-g3`，杀掉一个：

```text
杀掉之前：p1、p0 → 消费者 A；p2 → 消费者 B
杀掉 A：  p0、p1、p2 全归消费者 B
```

A 退出前已消费 8 条并提交书签，B 接手后收到 0 条（没有新消息）。
**结论**：成员变化触发重新分窗口，期间消费暂停；有幂等就不会因重分配重复处理。

## 6. 分区倾斜（热 key）

20 条消息全用 `key1`：

```bash
for i in $(seq 1 20); do echo "key1:$i"; done | \
  bin/kafka-console-producer.sh --bootstrap-server localhost:9092 \
  --topic lab3 --property parse.key=true --property key.separator=:

bin/kafka-get-offsets.sh --bootstrap-server localhost:9092 --topic lab3
```

```text
lab3:0:0
lab3:1:0
lab3:2:20
```

**结论**：20 条全挤在 2 号窗口，0/1 号空转。key 选不好，加 worker 也没用。
项目里 `file_id` 是自增 id，哈希分布基本均匀，3 分区够用。

## 7. 消息过期（retention）

topic 先保留 60 秒，能读到：

```bash
bin/kafka-topics.sh --bootstrap-server localhost:9092 \
  --create --topic lab-ret3 --partitions 1 --replication-factor 1 \
  --config retention.ms=600000

printf 'a\nb\nc\n' | bin/kafka-console-producer.sh \
  --bootstrap-server localhost:9092 --topic lab-ret3

bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 \
  --topic lab-ret3 --from-beginning --timeout-ms 5000
```

```text
a
b
c
Processed a total of 3 messages
```

把保留期改成 5 秒，等 12 秒：

```bash
bin/kafka-configs.sh --bootstrap-server localhost:9092 \
  --alter --entity-type topics --entity-name lab-ret3 \
  --add-config retention.ms=5000,segment.ms=1000
sleep 12
```

再读：**一条都没有**。

```text
earliest: lab-ret3:0:3
latest:   lab-ret3:0:3
```

**结论**：earliest 从 0 推进到 3，老消息被 Kafka 删掉，不是消费者删的。
消费停太久、消息超过 retention，就会永久跳过。

## 8. 顺带验证：broker 重启

为调快 retention 检查，重启过 broker。重启后旧数据还在：

```text
lab2:0:2
lab2:1:3
lab2:2:1
```

**结论**：单节点重启不丢已提交数据；会丢的是没开 `acks=all` / 没有副本时的 broker 崩溃。

## 9. 没有复现的问题

| 问题 | 为什么没跑 | 怎么理解 |
|---|---|---|
| `max.poll.interval` 超时 | console consumer 没有长任务 | 真实 worker 跑 ffmpeg 超过该值会被踢出组、触发 rebalance；配置要大于 `transcode_job_timeout` |
| 消息丢失 | 单节点、副本=1，无法安全演示 | 需要 `acks=all` + `min.insync.replicas` + 多副本 |
| DLQ | 需要真实 worker 重试耗尽 | worker 达到 `max_attempts` 后写死信 topic |
| broker 宕机时 producer 报错 | 未专门跑 | 停 broker 后 produce 会连接失败；恢复后 relay 重试即可 |

## 10. 对应到项目：哪些必须解决

| 问题 | 处理方式 | 落点 |
|---|---|---|
| 重复消费 | 条件 UPDATE 抢占 `queued → processing`，影响 0 行就跳过 | `cmd/transcode-worker` |
| 处理失败 | 改回 queued + 延迟 outbox；耗尽写 DLQ | worker + outbox-relay |
| 崩溃残留 processing | `locked_at` 超时回收 | outbox-relay 的 janitor |
| `max.poll.interval` | 配置大于转码超时 | `kafka_max_poll_interval` |
| 顺序 | `key=file_id`，无需代码 | complete 写 outbox 时 |
| 分区倾斜 | 自增 file_id，分布均匀；3 分区配 2 worker | 配置 |
| 消息过期 | retention 7 天，默认即可 | topic 配置 |
| broker 挂 / 丢消息 | 单节点是非目标，写进文档边界 | 不实现 |
| lag 监控 | 作业不做，排障用 `kafka-consumer-groups --describe` | runbook |

核心代码形态：

```sql
-- 抢任务：一条 SQL 完成「判断 + 改状态」
UPDATE video_transcodes
SET status='processing', worker_id=?, locked_at=now(), attempts=attempts+1
WHERE id=? AND status='queued';

-- 交任务：只允许当前 worker 改
UPDATE video_transcodes
SET status='ready', ...
WHERE id=? AND status='processing' AND worker_id=?;
```

处理成功后才 `CommitRecords`：**先干活、后记账** → 不丢但可能重复，重复由上面的条件更新吞掉。

## 11. 清理实验数据

```bash
for t in lab lab2 lab3 lab-ret lab-ret2 lab-ret3; do
  bin/kafka-topics.sh --bootstrap-server localhost:9092 --delete --topic "$t"
done
```

彻底重来：`docker rm -f kafka-lab` 后重新 `docker run`，容器内数据随删除清空。
实验 topic 只存在容器里，不影响项目数据库与 R2。
