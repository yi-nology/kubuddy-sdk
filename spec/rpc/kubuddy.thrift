// kubuddy.thrift — kubuddy 对内 RPC 契约（Kitex/Thrift，issue #14 + #29）
//
// 服务间通信约束（fuxi 平台纪律）：S2S 一律 Kitex + oekit NNS 发现名，禁止 HTTP 直连；
// HTTP 直连只能登记为集成面白名单（降级）。本契约是平台消费 kubuddy 能力的唯一 S2S 入口。
//
// 生成：
//   kitex -module github.com/yi-nology/kubuddy-service idl/rpc/kubuddy.thrift
// 产物：kitex_gen/kubuddyrpc/{kubuddyrpc.go,k-*.go} + kitex_gen/kubuddyrpc/kubuddyrpcservice/{client,server}.go
//
// 端点与发现：
//   · HTTP 主端口 9090（不变，819 例黄金对拍契约面锚在这个端口上）；
//   · RPC 端口 9091（默认，可用 SERVER_RPC_PORT 覆盖）——**独立端口**，
//     理由见 pkg/config/config.go 的 RPCPort 注释；
//   · NNS 注册名 "kubuddy-rpc"（与 HTTP 服务名 "kubuddy-service" 分名注册，
//     NNS 的 Instance 是单端口模型，两个端点各占一个名字）。
//
// 身份语义：
//   · 调用方是**服务账号**，不是人类 —— 凭据走机器 API Key（AK.SK），与 REST 面
//     同一套凭据表（kb_u_key_secret），不引入第二套身份体系；
//   · 凭据经 RPC metadata 传递（header: x-kubuddy-access-key）；
//   · 变更计划类接口按**凭据归属的用户**做 owner 校验，与 REST 面同口径。
//
// 范围（本版 = 只读面）：
//   平台优先消费「集群列表/详情、资源查询、变更计划状态」。写面（导入/删除集群、
//   审批/回滚计划）**不在本契约内**——写操作需要独立的幂等与审计口径，按需再开。
//
// 载荷口径：
//   每个对象既有**类型化的常用字段**（平台按字段消费），也有 payloadJson
//   （该对象在 REST 面的完整 JSON 原文，字段顺序对齐原版 Jackson）。
//   ⇒ 平台想读全量字段时用 payloadJson 即可，不必等契约跟着 REST 演进而发版。

namespace go kubuddyrpc

// ==================== 集群 ====================

// KubuddyCluster 是集群对象（对齐 REST 面 KuboardCluster 的常用字段）。
struct KubuddyCluster {
    1: string uid
    2: string name
    3: string importType        // spec.importType
    4: string importStatus      // status.importStatus
    5: string healthStatus      // status.status（集群缓存健康态）
    6: string createTime        // metadata.createTime
    7: string updateTime        // metadata.updateTime
    8: string payloadJson       // 完整 KuboardCluster JSON（REST 面原文）
}

struct ListClustersReq {
    1: optional string uid
    2: optional string name
    3: optional string importType
    4: optional string importStatus
    5: optional string healthStatus
    6: optional string sortBy
    7: optional string sortOrder
    8: optional i64 pageNum
    9: optional i64 pageSize
}

struct ListClustersResp {
    1: list<KubuddyCluster> list
    2: i64 total
    3: i64 pageNum
    4: i64 pageSize
}

struct GetClusterReq {
    1: string uid
}

struct GetClusterResp {
    1: KubuddyCluster cluster
}

// ==================== 资源查询 ====================

// K8sCacheItem 是集群缓存里的一个 K8s 对象（对齐 REST 面 ClusterCacheItem）。
struct K8sCacheItem {
    1: string id
    2: string clusterId
    3: string clusterName
    4: string deleteTime
    5: i32 healthValue
    6: string payloadJson       // 完整 ClusterCacheItem JSON（REST 面原文）
}

struct ListK8sObjectsReq {
    1: optional string clusterId
    2: optional string apiGroup
    3: optional string resource
    4: optional string name
    5: optional string aliveType      // dead ⇒ 查已删除表
    6: optional string orderBy
    7: optional string sortOrder
    8: optional i64 pageNum
    9: optional i64 pageSize
}

struct ListK8sObjectsResp {
    1: list<K8sCacheItem> list
    2: i64 total
    3: i64 pageNum
    4: i64 pageSize
}

// ==================== 变更计划 ====================

// ChangePlan 是变更计划（对齐 REST 面 plan 视图）。
struct ChangePlan {
    1: string planId
    2: string userId
    3: string clientName
    4: string status
    5: string dangerLevel
    6: string createdAt
    7: string expiresAt
    8: string approvedAt
    9: string payloadJson       // 完整 plan 视图 JSON（REST 面原文）
}

struct ListChangePlansReq {
    1: optional string status
    2: optional string planId
    3: optional string clientName
    4: optional i64 pageNum
    5: optional i64 pageSize
}

struct ListChangePlansResp {
    1: list<ChangePlan> list
    2: i64 total
    3: i64 pageNum
    4: i64 pageSize
}

struct GetChangePlanReq {
    1: string planId
}

struct GetChangePlanResp {
    1: ChangePlan plan
}

// ==================== 服务 ====================

service KubuddyRPCService {
    ListClustersResp ListClusters(1: ListClustersReq req)
    GetClusterResp GetCluster(1: GetClusterReq req)
    ListK8sObjectsResp ListK8sObjects(1: ListK8sObjectsReq req)
    ListChangePlansResp ListChangePlans(1: ListChangePlansReq req)
    GetChangePlanResp GetChangePlan(1: GetChangePlanReq req)
}
