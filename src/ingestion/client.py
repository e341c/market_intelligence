from pathlib import Path
from dotenv import dotenv_values
from coingecko_sdk import AsyncCoingecko

project_root = Path.cwd()
if project_root.name == "notebooks":
    project_root = project_root.parent

config = dotenv_values(project_root / ".env")
api_key = config.get("COINGECKO_PRO_API_KEY")

if not api_key:
    raise ValueError("COINGECKO_PRO_API_KEY is missing from the project's .env file")

def create_client() -> AsyncCoingecko:
    return AsyncCoingecko(
        pro_api_key=api_key,
        environment="pro",
    )