"""Run the five LlamaIndex Redis packages end to end against one engine.

Usage: python compat/llamaindex_e2e.py redis://HOST:PORT
Prints OK or FAIL for each step. Uses an 8-dim index, so no dataset is needed.
"""
import os, sys, traceback, uuid
URL = sys.argv[1]
from redis import Redis
results = []
def step(name, fn):
    try:
        out = fn(); results.append(("OK", name, "" if out is None else str(out)[:80]))
    except Exception as e:
        results.append(("FAIL", name, (type(e).__name__ + ": " + str(e)).replace("\n", " ")[:150]))

# 1. Vector store
from llama_index.vector_stores.redis import RedisVectorStore
from llama_index.core.vector_stores.types import VectorStoreQuery, MetadataFilters, MetadataFilter, FilterOperator
from llama_index.core.schema import TextNode
from redisvl.schema import IndexSchema
DIM = 8
schema = IndexSchema.from_dict({
    "index": {"name": "li_e2e", "prefix": "li_e2e"},
    "fields": [{"name": "id", "type": "tag"}, {"name": "doc_id", "type": "tag"},
               {"name": "text", "type": "text"}, {"name": "tenant", "type": "tag"},
               {"name": "vector", "type": "vector",
                "attrs": {"dims": DIM, "algorithm": "hnsw", "distance_metric": "cosine"}}]})
vs = {}
def mk():
    vs["s"] = RedisVectorStore(schema=schema, redis_client=Redis.from_url(URL), overwrite=True)
step("vector: connect + create index", mk)
def emb(i): v = [0.0] * DIM; v[i % DIM] = 1.0; v[(i + 1) % DIM] = 0.5; return v
nodes = [TextNode(text=t, id_=str(uuid.uuid4()), embedding=emb(i), metadata={"tenant": ten})
         for i, (t, ten) in enumerate([("hello world", "a"), ("dragonfly vectors", "a"), ("other tenant doc", "b")])]
for n, d in zip(nodes, ["docA", "docA", "docB"]):
    n.relationships = {}
    from llama_index.core.schema import NodeRelationship, RelatedNodeInfo
    n.relationships[NodeRelationship.SOURCE] = RelatedNodeInfo(node_id=d)
step("vector: add nodes", lambda: len(vs["s"].add(nodes)))
step("vector: KNN query", lambda: [n.text for n in vs["s"].query(VectorStoreQuery(query_embedding=emb(0), similarity_top_k=2)).nodes])
step("vector: KNN + tag filter", lambda: [n.text for n in vs["s"].query(VectorStoreQuery(
    query_embedding=emb(0), similarity_top_k=3,
    filters=MetadataFilters(filters=[MetadataFilter(key="tenant", value="b")]))).nodes])
step("vector: KNN + text filter", lambda: [n.text for n in vs["s"].query(VectorStoreQuery(
    query_embedding=emb(0), similarity_top_k=3,
    filters=MetadataFilters(filters=[MetadataFilter(key="text", value="hello", operator=FilterOperator.TEXT_MATCH)]))).nodes])
step("vector: delete by ref_doc_id", lambda: vs["s"].delete("docB"))
step("vector: re-create with overwrite", lambda: RedisVectorStore(schema=schema, redis_client=Redis.from_url(URL), overwrite=True) and None)
step("vector: delete_index", lambda: vs["s"].delete_index())

# 2-4. KV, docstore, index store
from llama_index.storage.kvstore.redis import RedisKVStore
from llama_index.storage.docstore.redis import RedisDocumentStore
from llama_index.storage.index_store.redis import RedisIndexStore
from llama_index.core.data_structs.data_structs import IndexDict
from llama_index.core.schema import Document
kv = {}
step("kvstore: connect", lambda: kv.setdefault("k", RedisKVStore(redis_uri=URL)) and None)
step("kvstore: put/get", lambda: (kv["k"].put("k1", {"a": 1}, collection="c"), kv["k"].get("k1", collection="c"))[1])
step("kvstore: get_all/delete", lambda: (len(kv["k"].get_all(collection="c")), kv["k"].delete("k1", collection="c")))
step("docstore: add/get/delete", lambda: (lambda ds: (ds.add_documents([Document(text="doc", id_="d1")]),
      ds.get_document("d1").text, ds.delete_document("d1"))[1])(RedisDocumentStore.from_redis_client(Redis.from_url(URL), namespace="li_e2e")))
step("index store: add/get", lambda: (lambda st: (st.add_index_struct(IndexDict(index_id="i1")),
      st.get_index_struct("i1").index_id)[1])(RedisIndexStore.from_redis_client(Redis.from_url(URL), namespace="li_e2e")))

# 5. Chat store
from llama_index.storage.chat_store.redis import RedisChatStore
from llama_index.core.llms import ChatMessage
cs = {}
step("chat: connect (ttl)", lambda: cs.setdefault("c", RedisChatStore(redis_url=URL, ttl=300)) and None)
step("chat: set/get/add", lambda: (cs["c"].set_messages("u1", [ChatMessage(role="user", content="hi")]),
      cs["c"].add_message("u1", ChatMessage(role="assistant", content="yo")), len(cs["c"].get_messages("u1")))[2])
step("chat: get_keys/delete", lambda: (cs["c"].get_keys(), cs["c"].delete_messages("u1"))[0])

for r in results: print("%-4s %-34s %s" % r)
