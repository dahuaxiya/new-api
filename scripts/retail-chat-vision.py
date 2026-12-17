"""从本地 models.dev/api.json 快照更新 Chat 看图能力，发布前需审阅目录差异。"""

import json
import re
import sys
from pathlib import Path

# 仅取原厂条目，避免同名中转商的能力覆盖原厂声明。模型 ID 仍需与报价路由精确匹配。
PROVIDERS = ('google', 'openai', 'anthropic', 'xai', 'moonshotai', 'zai', 'deepseek', 'alibaba', 'mistral', 'minimax')


def vision_models(catalog):
    """只收录支持文字和图片输入、输出纯文字的模型；缺失供应商时拒绝覆盖原快照。"""
    result = set()
    for provider in PROVIDERS:
        models = catalog[provider]['models']
        if not models:
            raise ValueError(f'empty model catalog: {provider}')
        for name, model in models.items():
            modes = model.get('modalities', {})
            if not {'text', 'image'}.issubset(modes.get('input', [])) or modes.get('output') != ['text']:
                continue
            # 部分向量模型也列出 text 输出，但没有 Chat 对话能力。
            if 'embed' in name or not re.fullmatch(r'[A-Za-z0-9._:-]+', name):
                continue
            result.add(name)
    # 这些是本站已有的思考档位，只有基础模型仍支持看图时才能继承。不能对任意后缀做前缀匹配。
    levels = ('low', 'medium', 'high')
    for base, variants in {
        'gemini-3.8-flash': (*levels, 'tiered'),
        'gemini-4-carbon': levels,
        'gemini-4-hydrogen': (*levels, 'xhigh'),
        'gemini-4-neon': (*levels, 'xhigh'),
    }.items():
        if base in result:
            result.update(f'{base}-{level}' for level in variants if f'{base}-{level}' not in catalog['google']['models'])
    # 该稳定别名已通过本站 Chat 图片实测，原厂目录目前仅含其他版本名。
    result.add('deepseek-v4.1-flash')
    return result


if __name__ == '__main__':
    source = json.loads(Path(sys.argv[1]).read_bytes())
    names = vision_models(source)
    destination = Path(__file__).resolve().parents[1] / 'service' / 'retail_chat_vision.txt'
    destination.write_text(''.join(name + '\n' for name in sorted(names)), encoding='utf-8')
