import base64, json, urllib.request  # декодирование данных, JSON и HTTP из стандартной библиотеки

POOL = "Czfq3xZZDmsdGdUyrNLtRhGc47cXcZtLG4crryfu44zE"  # адрес пула Whirlpool
RPC = "https://api.mainnet-beta.solana.com"            # публичный RPC, для одного запроса хватит
ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"  # алфавит base58
# Смещения полей в аккаунте Whirlpool, в байтах от начала.
OFFSETS = {"mint_a": 101, "base_vault": 133, "mint_b": 181, "quote_vault": 213}

def b58(raw):
    """Переводит байты адреса в строку base58."""
    n, out = int.from_bytes(raw, "big"), ""  # байты как одно большое число
    while n:
        n, r = divmod(n, 58)                 # очередной разряд в системе с основанием 58
        out = ALPHABET[r] + out
    # Каждый ведущий нулевой байт кодируется символом "1".
    return "1" * (len(raw) - len(raw.lstrip(b"\0"))) + out

def main():
    """Загружает аккаунт пула и печатает адреса mint и vault."""
    body = {"jsonrpc": "2.0", "id": 1, "method": "getAccountInfo",
            "params": [POOL, {"encoding": "base64"}]}  # тело JSON-RPC запроса
    req = urllib.request.Request(RPC, json.dumps(body).encode(),
                                 {"Content-Type": "application/json"})
    reply = json.load(urllib.request.urlopen(req))     # ответ узла
    data = base64.b64decode(reply["result"]["value"]["data"][0])  # сырые байты аккаунта
    for name, off in OFFSETS.items():
        print(name, b58(data[off:off + 32]))           # адрес занимает 32 байта

main()