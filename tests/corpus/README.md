# 测试语料

这里只放**可公开**的样本（例如自造的 `synthetic-table.pdf`）。

真实客户/个人文档不要提交：把本地样本放在 `tests/corpus/local/`（已在 `.gitignore` 中排除），
或放到仓库外，用 `tests/bench.sh <目录>` 指定。

```bash
mkdir -p tests/corpus/local
cp ~/某合同.pdf tests/corpus/local/
./tests/bench.sh tests/corpus/local
```

> ⚠️ 首版提交里曾包含三份本机测试 PDF（个人材料），已从索引移除但仍在历史中。
> **对外发布前必须清理历史**（`git filter-repo` 或重建仓库）。
