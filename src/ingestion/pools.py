from datetime import datetime, timezone
from typing import Any
from coingecko_sdk import AsyncCoingecko


def as_dict(value):
    if hasattr(value, "model_dump"):
        return value.model_dump()
    return value or {}


async def fetch_pools(
    client: AsyncCoingecko,
    network: str = "solana",
    min_liquidity_usd: float = 500_000,
    min_volume_24h_usd: float = 100_000,
    min_age_days: int = 7,
) -> list[dict[str, Any]]:
    """Fetch pools and return those that pass the screening criteria.

    Each returned dictionary contains:
        pool_address: Pool address (primary identifier)
        name: Pool name, for display
        liquidity_usd: Liquidity in USD
        volume_24h_usd: 24-hour volume in USD
        age_days: Pool age in days
        trades_24h: Number of buys and sells in the last 24 hours
        completeness: Fraction of required fields present
        raw: Original pool data as a dictionary
    """
    response = await client.onchain.networks.pools.get(
        network=network,
        page=1,
        sort="h24_volume_usd_desc",
    )

    now = datetime.now(timezone.utc)
    filtered = []

    for item in response.data:
        pool = as_dict(item)
        attrs = as_dict(pool.get("attributes")) # type: ignore

        liquidity = float(attrs.get("reserve_in_usd") or 0)
        volume = as_dict(attrs.get("volume_usd"))
        volume_24h = float(volume.get("h24") or 0)

        created_at = attrs.get("pool_created_at")
        if not created_at:
            continue

        created_at = datetime.fromisoformat(created_at.replace("Z", "+00:00"))
        age_days = (now - created_at).days

        transactions = as_dict(attrs.get("transactions"))
        transactions_24h = as_dict(transactions.get("h24"))
        trade_count_24h = (
            int(transactions_24h.get("buys") or 0)
            + int(transactions_24h.get("sells") or 0)
        )

        # Require the main screening fields to be present.
        required_fields = (
            attrs.get("address"),
            attrs.get("reserve_in_usd"),
            volume.get("h24"),
            attrs.get("pool_created_at"),
        )
        completeness = sum(value is not None for value in required_fields) / len(required_fields)

        if (
            liquidity >= min_liquidity_usd
            and volume_24h >= min_volume_24h_usd
            and age_days >= min_age_days
            and trade_count_24h > 0
            and completeness >= 0.95
        ):
            filtered.append({
                "pool_address": attrs.get("address"),  # primary identifier
                "name": attrs.get("name"),             # display only
                "liquidity_usd": liquidity,
                "volume_24h_usd": volume_24h,
                "age_days": age_days,
                "trades_24h": trade_count_24h,
                "completeness": completeness,
                "raw": pool,
            })

    return filtered